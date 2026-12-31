package scan

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/ffrangit/diskanner/internal/store"
)

// Each scan starts with an empty index. B.Loop excludes dataset creation,
// cleanup and the priming scan. Fixed names and topology need no random seed.
func BenchmarkScan(b *testing.B) {
	for _, shape := range []string{"Wide4096", "Tree64x64", "Depth96", "Links4096", "Million"} {
		b.Run(shape, func(b *testing.B) {
			if shape == "Million" && os.Getenv("DISKANNER_BENCH_MILLION") != "1" {
				b.Skip("set DISKANNER_BENCH_MILLION=1 to create one million files")
			}
			root := b.TempDir()
			makeFiles := func(dir string, n int) {
				for i := 0; i < n; i++ {
					must(b, os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%06d", i)), nil, 0600))
				}
			}
			var count int
			switch shape {
			case "Wide4096":
				makeFiles(root, 4096)
				count = 4097
			case "Tree64x64", "Million":
				dirs, files := 64, 64
				if shape == "Million" {
					dirs, files = 1000, 1000
				}
				for i := 0; i < dirs; i++ {
					dir := filepath.Join(root, fmt.Sprintf("d%04d", i))
					must(b, os.Mkdir(dir, 0700))
					makeFiles(dir, files)
				}
				count = 1 + dirs*(files+1)
			case "Depth96":
				dir := root
				for range 96 {
					dir = filepath.Join(dir, "d")
					must(b, os.Mkdir(dir, 0700))
				}
				count = 97
			case "Links4096":
				source := filepath.Join(root, "source")
				must(b, os.WriteFile(source, []byte("payload"), 0600))
				for i := 0; i < 4096; i++ {
					must(b, os.Link(source, filepath.Join(root, fmt.Sprintf("h%06d", i))))
				}
				count = 4098
			}
			scan := func() *Session {
				b.Helper()
				s, err := Run(b.Context(), root, Options{})
				must(b, err)
				if e, _ := s.Index.Entry(store.Root); e.Partial || s.Index.Len() != count {
					b.Fatalf("incomplete fixture: %d entries, %d issues", s.Index.Len(), s.Issues)
				}
				return s
			}
			prime := scan()
			reserved := prime.Index.ReservedBytes()
			b.ReportAllocs()
			for b.Loop() {
				scan()
			}
			b.ReportMetric(float64(count*b.N)/b.Elapsed().Seconds(), "entries/s")
			b.ReportMetric(float64(reserved)/float64(count), "index-B/entry")
		})
	}
}
