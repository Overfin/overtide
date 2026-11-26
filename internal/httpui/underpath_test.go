package httpui

import "testing"

// A path is under a root when it's the root or inside it, written any
// way; a sibling sharing the root's prefix, or a path climbing out, isn't.
func TestUnderPath(t *testing.T) {
	for _, c := range []struct {
		root, p string
		want    bool
	}{
		{"/data/media", "/data/media/films/a.mkv", true},
		{"/data/media/", "/data/media", true},
		{"/data/media", "/data/media/./films/../films/a.mkv", true},
		{"/data/media", "/data/media2/a.mkv", false},
		{"/data/media", "/data/media/../other/a.mkv", false},
		{"/data/media", "/data", false},
		{"/data/media", "/data/media/..a/b", true}, // a folder named "..a" is inside
		{"/", "/anything", true},
	} {
		if got := underPath(c.root, c.p); got != c.want {
			t.Errorf("%q under %q: %v", c.p, c.root, got)
		}
	}
}
