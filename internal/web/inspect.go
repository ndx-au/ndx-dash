package web

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ndx-au/ndx-dash/internal/providers/ndxip"
)

// Only explicit startup paths or public upload fields may reach InspectBundle.
func (s *server) inspect(r *http.Request, a *session) (ndxip.Observation, error) {
	var empty ndxip.Observation
	if a.source.Demo != nil {
		return empty, os.ErrPermission
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		var input struct{ Generation uint64 }
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if s.bundle == "" || decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF || input.Generation != a.target.Generation {
			return empty, os.ErrInvalid
		}
		return ndxip.InspectBundle(s.bundle, s.pin, time.Now())
	}
	reader, err := r.MultipartReader()
	if err != nil {
		return empty, err
	}
	dir, err := os.MkdirTemp("", "public-")
	if err != nil {
		return empty, err
	}
	defer os.RemoveAll(dir)
	paths := map[string]string{}
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return empty, err
		}
		key, name := part.FormName(), part.FileName()
		if paths[key] != "" || !(key == "bundle" && strings.HasPrefix(name, "bundle-") && strings.HasSuffix(name, ".ndx") || key == "pin" && name == "pin.json") {
			return empty, os.ErrInvalid
		}
		paths[key] = filepath.Join(dir, name)
		f, err := os.OpenFile(paths[key], os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return empty, err
		}
		_, err = io.Copy(f, part)
		closeErr := f.Close()
		if err != nil || closeErr != nil {
			return empty, os.ErrInvalid
		}
	}
	return ndxip.InspectBundle(paths["bundle"], paths["pin"], time.Now())
}
