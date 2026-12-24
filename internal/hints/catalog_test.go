package hints

import (
	"github.com/ndx-au/ndx-dash/internal/onboarding"
	"slices"
	"strings"
	"testing"
)

func TestCatalog(t *testing.T) {
	seen := map[string]bool{}
	for _, h := range Catalog() {
		for _, v := range []string{h.ID, h.Title, h.Short, h.What, h.Why, h.Action, h.Step} {
			if strings.TrimSpace(v) == "" {
				t.Fatal(h)
			}
		}
		steps := onboarding.Steps(h.Tutorial)
		if seen[h.ID] || len(h.Short) > 80 || strings.ContainsAny(h.Short, "\n\t") || !slices.Contains(steps[:], h.Step) || !slices.Contains([]string{"execution", "review", "access", "trust"}, h.FAQ) {
			t.Fatal(h)
		}
		seen[h.ID] = true
	}
	if len(seen) < 15 {
		t.Fatal("missing concepts")
	}
}
