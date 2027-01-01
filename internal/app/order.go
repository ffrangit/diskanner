package app

import (
	"context"
	"slices"

	"github.com/ffrangit/diskanner/internal/analysis"
)

type ordering struct {
	rows  []uint32
	ranks []uint32
	start int
}

func rank(ctx context.Context, raw *observations, view listingKey, before [2]ordering, shared uint32) [2]ordering {
	tail := make([]uint32, 0, raw.len-shared)
	for i := shared; i < raw.len; i++ {
		if i%256 == 0 && ctx.Err() != nil {
			return [2]ordering{}
		}
		e := raw.at(i)
		if !view.issues && (view.filter == Directories && e.kind != analysis.Directory ||
			view.filter == Files && e.kind == analysis.Directory || !containsFold(e.name, view.search)) {
			continue
		}
		tail = append(tail, i)
	}
	distinct := !view.issues && view.order != Name && raw.mixedSizes
	var result [2]ordering
	for i := 0; i < 2; i++ {
		if i == 1 && !distinct {
			result[i] = result[0]
			break
		}
		metric := Metric(i)
		indices := tail
		if distinct && i == 0 {
			indices = slices.Clone(tail)
		}
		compare := func(a, b uint32) int { return compareRows(raw.at(a), raw.at(b), view, metric) }
		if !view.issues {
			indices = sortOffsets(ctx, indices, compare)
		}
		if ctx.Err() != nil {
			return [2]ordering{}
		}
		rows := indices
		if prior := before[i].rows; len(prior) != 0 {
			rows = make([]uint32, len(prior)+len(indices))
			mergeOffsets(ctx, rows, prior, indices, compare)
		}
		result[i].rows = rows
		if len(rows) > 256 {
			result[i].ranks = make([]uint32, raw.len)
			for j, v := range rows {
				if j%4096 == 0 && ctx.Err() != nil {
					return [2]ordering{}
				}
				result[i].ranks[v] = uint32(j) + 1
			}
		}
	}
	return result
}

const sortRun = 8192

// Sort compact offsets in bounded runs. The merges and the creation of runs
// check cancellation, so a discarded result does not delay its replacement.
func sortOffsets(ctx context.Context, values []uint32, compare func(uint32, uint32) int) []uint32 {
	for start := 0; start < len(values) && ctx.Err() == nil; start += sortRun {
		slices.SortFunc(values[start:min(start+sortRun, len(values))], compare)
	}
	if len(values) <= sortRun || ctx.Err() != nil {
		return values
	}
	dst := make([]uint32, len(values))
	for width := sortRun; width < len(values) && ctx.Err() == nil; width *= 2 {
		for start := 0; start < len(values); start += 2 * width {
			middle, end := min(start+width, len(values)), min(start+2*width, len(values))
			if !mergeOffsets(ctx, dst[start:end], values[start:middle], values[middle:end], compare) {
				return nil
			}
		}
		values, dst = dst, values
	}
	return values
}

func mergeOffsets(ctx context.Context, dst, a, b []uint32, compare func(uint32, uint32) int) bool {
	i, j, k := 0, 0, 0
	for i < len(a) && j < len(b) {
		if k%4096 == 0 && ctx.Err() != nil {
			return false
		}
		if compare(a[i], b[j]) <= 0 {
			dst[k] = a[i]
			i++
		} else {
			dst[k] = b[j]
			j++
		}
		k++
	}
	k += copy(dst[k:], a[i:])
	copy(dst[k:], b[j:])
	return ctx.Err() == nil
}
