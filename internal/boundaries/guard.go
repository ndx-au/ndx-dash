// Package boundaries checks the public source tree without loading its dependencies.
package boundaries

import (
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"regexp"
	"strconv"
	"strings"
)

var forbidden = regexp.MustCompile(`(?i)(ndx-au/(sentinel|ndxhq)|internal[/]drm|\bhomelab\b|[\w-]+\.(lab|lan|home\.arpa)\b|\b(10\.\d{1,3}|192\.168|172\.(1[6-9]|2[0-9]|3[01]))(\.\d{1,3}){2}\b)`)

func Check(tree fs.FS) error {
	return fs.WalkDir(tree, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch d.Name() {
		case ".git":
			if d.IsDir() {
				return fs.SkipDir
			}
		case "package.json", "node_modules", "package-lock.json", "yarn.lock", "pnpm-lock.yaml":
			return fmt.Errorf("%s: Node artifact", path)
		}
		if d.IsDir() || (!strings.HasSuffix(path, ".go") && d.Name() != "go.mod") {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s: source symlink", path)
		}
		b, err := fs.ReadFile(tree, path)
		if err != nil {
			return err
		}
		if forbidden.Match(b) {
			return fmt.Errorf("%s: prohibited dependency or lab marker", path)
		}
		if strings.HasSuffix(path, ".go") {
			f, err := parser.ParseFile(token.NewFileSet(), path, b, parser.ImportsOnly)
			if err != nil {
				return err
			}
			for _, spec := range f.Imports {
				v, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					return err
				}
				if forbidden.MatchString(v) {
					return fmt.Errorf("%s: prohibited import", path)
				}
			}
		}
		return nil
	})
}
