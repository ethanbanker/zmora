package skill

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
)

type File struct{ Path, Text string }

// Problem is one file that cannot be used. The others still load.
type Problem struct{ Path, Why string }

// Scan reads every .md file under dir. No folder, or none configured, is an empty
// library. READMEs and hidden folders are skipped; links are not followed.
func Scan(dir string) ([]File, []Problem) {
	if dir == "" {
		return nil, nil
	}
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, []Problem{{dir, err.Error()}}
	}
	defer root.Close()
	var files []File
	var bad []Problem
	fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			bad = append(bad, Problem{p, err.Error()})
			return nil // carry on with the rest
		case d.IsDir() && p != "." && strings.HasPrefix(d.Name(), "."):
			return fs.SkipDir
		case d.IsDir() || !strings.HasSuffix(strings.ToLower(p), ".md") || strings.EqualFold(d.Name(), "readme.md"):
			return nil
		case !d.Type().IsRegular():
			bad = append(bad, Problem{p, "not a regular file"})
			return nil
		}
		text, err := read(root, p)
		if err != nil {
			bad = append(bad, Problem{p, err.Error()})
			return nil
		}
		files = append(files, File{p, text})
		return nil
	})
	return files, bad
}

func read(root *os.Root, p string) (string, error) {
	f, err := root.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err == nil && len(b) > MaxBytes {
		err = fmt.Errorf("larger than %d bytes", MaxBytes)
	}
	return string(b), err
}
