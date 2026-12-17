package api

import "testing"

// BUG: PUT /prefs/{key} accepts a body without the required `value`
// (api/openapi.yaml: PutPref body `required: [value]`, 400 documented) and
// stores null. Open: rejecting it means deciding whether an explicit null is
// a valid preference value (the generated types cannot tell missing from
// null).
func TestPutPrefRequiresValue(t *testing.T) {
	env := newAPIEnv(t)
	res, body := env.do("PUT", "/api/prefs/web.test.layout", map[string]any{})
	if res.StatusCode != 400 {
		t.Fatalf("PUT /prefs without value: %d %s, want 400", res.StatusCode, body)
	}
}
