package scan

import (
	"context"
	"errors"
	"os"
	"sync"

	"github.com/ffrangit/diskanner/internal/scan/linuxfs"
	"golang.org/x/sys/unix"
)

const maxObservations = 2 * MaxWorkers

type observation struct {
	node linuxfs.Node
	err  error
	open bool
}

type observationTask struct {
	parent  int
	names   [2]string
	results [2]*observation
}

// The coordinator is the only sender and owns the free list. Every name
// has a result slot before its range is dispatched. Workers borrow one
// directory descriptor until the group joins, then the coordinator owns
// every successful node.
type observationPool struct {
	tasks    chan observationTask
	workers  sync.WaitGroup
	group    sync.WaitGroup
	slots    []observation
	free     []*observation
	disabled bool
}

func newObservationPool(ctx context.Context, workers int, openChild func(int, string) (linuxfs.Node, error)) *observationPool {
	p := &observationPool{
		tasks: make(chan observationTask, workers),
		slots: make([]observation, 2*workers),
		free:  make([]*observation, 0, 2*workers),
	}
	for i := range p.slots {
		p.free = append(p.free, &p.slots[i])
	}
	for range workers {
		p.workers.Go(func() {
			for task := range p.tasks {
				for i, result := range task.results {
					if result == nil {
						break
					}
					if err := ctx.Err(); err != nil {
						result.err = err
					} else {
						node, err := openChild(task.parent, task.names[i])
						*result = observation{node: node, err: err, open: err == nil}
					}
				}
				p.group.Done()
			}
		})
	}
	return p
}

func (p *observationPool) available() int {
	if p == nil || p.disabled {
		return 0
	}
	return len(p.free)
}

func (p *observationPool) observe(parent int, names []string, results []*observation) []*observation {
	count := min(len(names), len(p.free))
	start := len(p.free) - count
	results = append(results, p.free[start:]...)
	p.free = p.free[:start]
	// Keep one range per worker when there are enough names. The queue
	// fits every range even if all workers are already inside an open.
	tasks := min(count, cap(p.tasks))
	pairs := count - tasks
	p.group.Add(tasks)
	for i := 0; i < count; i++ {
		task := observationTask{parent: parent, names: [2]string{names[i]}, results: [2]*observation{results[i]}}
		if pairs > 0 {
			i++
			task.names[1] = names[i]
			task.results[1] = results[i]
			pairs--
		}
		p.tasks <- task
	}
	// Joining before admission keeps all filesystem work in the active
	// directory and keeps the parent descriptor alive for every borrower.
	p.group.Wait()
	for _, result := range results {
		if p.recoverDescriptorPressure(result.err) {
			break
		}
	}
	return results
}

func (p *observationPool) release(result *observation) {
	if result.open {
		result.node.Close()
	}
	*result = observation{}
	p.free = append(p.free, result)
}

func (p *observationPool) recoverDescriptorPressure(err error) bool {
	if p == nil || p.disabled || (!errors.Is(err, unix.EMFILE) && !errors.Is(err, unix.ENFILE)) {
		return false
	}
	// Speculative pins can consume descriptors needed by the DFS. Drop
	// every pending observation, including those of ancestors.
	p.disabled = true
	for i := range p.slots {
		if p.slots[i].open {
			p.slots[i].node.Close()
			p.slots[i].open = false
		}
	}
	return true
}

func (p *observationPool) close() {
	close(p.tasks)
	p.workers.Wait()
}

func canObserveConcurrently(workers int) bool {
	var limit unix.Rlimit
	if unix.Getrlimit(unix.RLIMIT_NOFILE, &limit) != nil {
		return false
	}
	open, err := os.ReadDir("/proc/self/fd")
	// Reserve a full DFS stack, transient opens and room for unrelated
	// process activity. The kernel may still reject a later open.
	const reserve = maxOpenDirectories + 2 + 16
	return err == nil && limit.Cur >= uint64(len(open)+reserve+2*workers)
}
