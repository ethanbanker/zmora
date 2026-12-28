package memory

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// manyNotes writes 5,000 notes of about 4 KB, in folders of perFolder. One in
// every matchEvery is about the dentist.
func manyNotes(b *testing.B, perFolder, matchEvery int) string {
	dir := b.TempDir()
	filler := strings.Repeat("Ordinary words about gardens, weather and errands of the week. ", 64)[:4000]
	for i := range 5000 {
		p := filepath.Join(dir, fmt.Sprintf("Folder %d/note %d.md", i/perFolder, i))
		os.MkdirAll(filepath.Dir(p), 0o755)
		about := "groceries"
		if i%matchEvery == 0 {
			about = "dentist appointment"
		}
		text := fmt.Sprintf("# Note %d\n\n%s\n\n## Plans\n\nThe %s number %d.\n", i, filler, about, i)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			b.Fatal(err)
		}
	}
	return dir
}

// A search reads every note again. These say whether that is fast enough.
func BenchmarkSearch5000In50Folders(b *testing.B)         { benchSearch(b, 100, 100) }
func BenchmarkSearch5000In50FoldersAllMatch(b *testing.B) { benchSearch(b, 100, 1) }
func BenchmarkSearch5000InOneFolder(b *testing.B)         { benchSearch(b, 5000, 100) }

func benchSearch(b *testing.B, perFolder, matchEvery int) {
	dir := manyNotes(b, perFolder, matchEvery)
	n, err := OpenNotes(NoteScope{Root: dir, Include: []string{"."}, Exclude: []string{"People"}})
	if err != nil {
		b.Fatal(err)
	}
	defer n.Close()
	for b.Loop() {
		f, err := n.Search("dentist appointment", MaxPassages)
		if err != nil || len(f.Passages) != MaxPassages || (f.Searched != 5000 && !f.Late) {
			b.Fatal(err, f.Searched, len(f.Passages))
		}
		b.ReportMetric(float64(f.Searched), "notes")
	}
}
