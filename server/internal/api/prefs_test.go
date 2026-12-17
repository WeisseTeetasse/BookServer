package api

import "testing"

// PUT /prefs/{key} needs a value (api/openapi.yaml: PutPref body `required:
// [value]`, 400 documented); null is not one either (owner, 2026-12-17).
// Nothing is stored for a refused body.
func TestPutPrefRequiresValue(t *testing.T) {
	env := newAPIEnv(t)
	for name, body := range map[string]any{
		"no value":   map[string]any{},
		"null value": map[string]any{"value": nil},
	} {
		res, out := env.do("PUT", "/api/prefs/web.test.layout", body)
		if res.StatusCode != 400 {
			t.Errorf("%s: %d %s, want 400", name, res.StatusCode, out)
		}
	}
	if res, out := env.do("GET", "/api/prefs/web.test.layout", nil); res.StatusCode != 404 {
		t.Errorf("after refused writes: %d %s, want 404 (nothing stored)", res.StatusCode, out)
	}
	for _, v := range []any{false, 0, "", []any{}, map[string]any{}} {
		if res, out := env.do("PUT", "/api/prefs/web.test.layout", map[string]any{"value": v}); res.StatusCode != 200 {
			t.Errorf("value %#v: %d %s, want 200", v, res.StatusCode, out)
		}
	}
}
