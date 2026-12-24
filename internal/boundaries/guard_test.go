package boundaries

import (
	"os"
	"strings"
	"testing"
	"testing/fstest"
)

func TestRepository(t *testing.T) {
	if err := Check(os.DirFS("../..")); err != nil {
		t.Fatal(err)
	}
}
func TestForbidden(t *testing.T) {
	for name, body := range map[string]string{"bad.go": "package bad\nimport \"github.com/ndx-au/" + "sentinel/internal/api\"", "go.mod": "require github.com/ndx-au/" + "ndxhq v1.0.0", "package.json": "", "node_modules/x": "", "lab.go": "package bad // " + "192." + "168.7.8", "host.go": "package bad // home" + "lab"} {
		err := Check(fstest.MapFS{name: &fstest.MapFile{Data: []byte(body)}})
		if err == nil || !strings.Contains(err.Error(), strings.Split(name, "/")[0]) {
			t.Fatalf("%s: %v", name, err)
		}
		t.Log(err)
	}
}
