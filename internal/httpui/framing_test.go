package httpui

import (
	"strings"
	"testing"
)

// Every answer, signed in or not, refuses to be framed by another site and
// lets the page load only Overtide's own files.
func TestPagesRefuseFraming(t *testing.T) {
	handler, _ := newAuthTestServer(t)
	for _, path := range []string{"/", "/library", "/api/session", "/api/home"} {
		h := getPath(t, handler, path, nil).Header()
		if h.Get("Content-Security-Policy") != contentSecurity || h.Get("X-Frame-Options") != "DENY" || h.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: %v", path, h)
		}
	}
}

// The panel's theme (its switch) is set before the first paint by the
// kit's script, a file of Overtide's own (no inline script), served signed
// out too.
func TestThemeScript(t *testing.T) {
	handler, _ := newAuthTestServer(t)
	if page := getPath(t, handler, "/", nil).Body.String(); !strings.Contains(page, `<script src="/theme-head.js"></script>`) {
		t.Errorf("no theme script in the page: %s", page)
	}
	if rec := getPath(t, handler, "/theme-head.js", nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "'overfin-panel-theme'") {
		t.Errorf("the theme script: %d %s", rec.Code, rec.Body.String())
	}
}
