package control

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// putHeaders are the headers a signed-in write from the UI carries: JSON,
// and the same-origin Origin the CSRF check wants.
func putHeaders() map[string]string {
	return map[string]string{"Content-Type": "application/json", "Origin": "http://" + host}
}

func TestPreferencesGetDefaults(t *testing.T) {
	ts := newTestServer(t)
	rec := ts.raw(http.MethodGet, "/api/preferences", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET: %d %q", rec.Code, rec.Body.String())
	}
	var got Preferences
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := Preferences{
		TimeFormat: "auto", DateFormat: "auto", TimeZone: "browser",
		NumberFormat: "auto", TimesInLists: "relative", Theme: "system",
		RowsPerPage: defRowsPerPage, StartPage: defStartPage,
		Notifications: Notifications{Events: []string{}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("defaults: %+v, want %+v", got, want)
	}
}

func TestPreferencesNeedsASession(t *testing.T) {
	ts := newTestServer(t)
	anon := &testServer{t: t, s: ts.s}
	rec := anon.raw(http.MethodGet, "/api/preferences", "", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("GET without a session: %d", rec.Code)
	}
	rec = anon.raw(http.MethodPut, "/api/preferences", `{"theme":"dark"}`,
		map[string]string{"Content-Type": "application/json"})
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("PUT without a session: %d", rec.Code)
	}
}

func TestPreferencesNeedsSameOrigin(t *testing.T) {
	ts := newTestServer(t)
	// A signed-in write from another origin is refused: the session alone
	// does not make a change.
	rec := ts.raw(http.MethodPut, "/api/preferences", `{"theme":"dark"}`,
		map[string]string{"Content-Type": "application/json", "Origin": "http://evil.example"})
	if rec.Code != http.StatusForbidden {
		t.Errorf("PUT from another origin: %d", rec.Code)
	}
}

func TestPreferencesSetAndRead(t *testing.T) {
	ts := newTestServer(t)
	body := `{"timeFormat":"24h","dateFormat":"iso","timeZone":"Europe/Berlin",` +
		`"numberFormat":"de","timesInLists":"exact","theme":"dark","rowsPerPage":50,` +
		`"startPage":"runs","notifications":{"enabled":true,"events":["needs_you","run_finished"]}}`
	rec := ts.raw(http.MethodPut, "/api/preferences", body, putHeaders())
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT: %d %q", rec.Code, rec.Body.String())
	}
	var got Preferences
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	var want Preferences
	if err := json.Unmarshal([]byte(body), &want); err != nil {
		t.Fatal(err)
	}
	want.Notifications.Events = []string{"needs_you", "run_finished"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("PUT answered %+v, want %+v", got, want)
	}
	// A read answers the same document back, and the file holds it.
	rec = ts.raw(http.MethodGet, "/api/preferences", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET: %d", rec.Code)
	}
	var again Preferences
	if err := json.Unmarshal(rec.Body.Bytes(), &again); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(again, want) {
		t.Errorf("GET answered %+v, want %+v", again, want)
	}
	if _, err := os.ReadFile(ts.s.preferencesPath()); err != nil {
		t.Errorf("the preferences file was not written: %v", err)
	}
}

// TestPreferencesReplaceWhole checks the contract the pages rely on: a PUT
// stores the document it is given, whole. A field the body leaves out goes
// back to its default - the UI always sends the full object.
func TestPreferencesReplaceWhole(t *testing.T) {
	ts := newTestServer(t)
	rec := ts.raw(http.MethodPut, "/api/preferences", `{"timeFormat":"24h","rowsPerPage":100}`, putHeaders())
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT: %d %q", rec.Code, rec.Body.String())
	}
	rec = ts.raw(http.MethodPut, "/api/preferences", `{"theme":"dark"}`, putHeaders())
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT: %d %q", rec.Code, rec.Body.String())
	}
	rec = ts.raw(http.MethodGet, "/api/preferences", "", nil)
	var got Preferences
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Theme != "dark" || got.TimeFormat != "auto" || got.RowsPerPage != defRowsPerPage {
		t.Errorf("after a partial PUT: %+v", got)
	}
}

func TestPreferencesAcceptsZones(t *testing.T) {
	ts := newTestServer(t)
	for _, zone := range []string{"UTC", "browser", "Europe/Berlin", "America/New_York", "Asia/Tokyo"} {
		rec := ts.raw(http.MethodPut, "/api/preferences", `{"timeZone":"`+zone+`"}`, putHeaders())
		if rec.Code != http.StatusOK {
			t.Errorf("zone %q: %d %q", zone, rec.Code, rec.Body.String())
		}
	}
}

func TestPreferencesRefuse(t *testing.T) {
	ts := newTestServer(t)
	cases := []struct{ name, body string }{
		{"unknown key", `{"bogus":true}`},
		{"unknown nested key", `{"notifications":{"bogus":1}}`},
		{"bad time format", `{"timeFormat":"24-hour"}`},
		{"bad date format", `{"dateFormat":"ddmmyyyy"}`},
		{"unknown zone", `{"timeZone":"Mars/Olympus_Mons"}`},
		{"zone too long", `{"timeZone":"` + strings.Repeat("A", 100) + `"}`},
		{"zone path shape", `{"timeZone":"../../etc/passwd"}`},
		{"bad number format", `{"numberFormat":"fr"}`},
		{"bad times in lists", `{"timesInLists":"absolute"}`},
		{"old theme name", `{"theme":"graphite"}`},
		{"bad rows per page", `{"rowsPerPage":30}`},
		{"bad start page", `{"startPage":"billing"}`},
		{"bad notice event", `{"notifications":{"events":["bogus"]}}`},
		{"wrong type", `{"rowsPerPage":"25"}`},
		{"trailing data", `{"theme":"dark"} {}`},
		{"not an object", `[1,2,3]`},
	}
	for _, tc := range cases {
		rec := ts.raw(http.MethodPut, "/api/preferences", tc.body, putHeaders())
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %q", tc.name, rec.Code, rec.Body.String())
		}
	}
	// None of the refusals stored anything: a read still answers the
	// defaults.
	rec := ts.raw(http.MethodGet, "/api/preferences", "", nil)
	var got Preferences
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.TimeFormat != "auto" || got.Theme != "system" || got.RowsPerPage != defRowsPerPage {
		t.Errorf("a refused PUT changed the stored document: %+v", got)
	}
}

// TestPreferencesSurviveARestart stores preferences, starts a second
// Control Center over the same directory, and reads them back: the phone
// and the next browser get the same settings.
func TestPreferencesSurviveARestart(t *testing.T) {
	ts := newTestServer(t)
	rec := ts.raw(http.MethodPut, "/api/preferences",
		`{"timeFormat":"12h","timeZone":"America/New_York","rowsPerPage":10}`, putHeaders())
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT: %d %q", rec.Code, rec.Body.String())
	}
	cfg, lib := ConfigPaths(ts.dir)
	s2, err := NewServer(cfg, lib, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	s2.auth.setHosts([]string{host, "localhost:7878"})
	ts2 := &testServer{t: t, s: s2, dir: ts.dir}
	rec = ts2.raw(http.MethodGet, "/login?token="+s2.auth.loginToken, "", nil)
	loc := rec.Header().Get("Location")
	session, ok := strings.CutPrefix(loc, "/#session=")
	if rec.Code != http.StatusSeeOther || !ok || len(session) != 64 {
		t.Fatalf("login: %d %q", rec.Code, loc)
	}
	ts2.session = session
	rec = ts2.raw(http.MethodGet, "/api/preferences", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET after restart: %d %q", rec.Code, rec.Body.String())
	}
	var got Preferences
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.TimeFormat != "12h" || got.TimeZone != "America/New_York" || got.RowsPerPage != 10 {
		t.Errorf("after restart: %+v", got)
	}
}

// FuzzPreferences feeds the preferences decoder whatever a browser could
// send. The answer is either a refusal or a document the pages can read:
// every field inside its list, the zone known to the database, and the
// effective document stable through a round trip over JSON.
func FuzzPreferences(f *testing.F) {
	f.Add([]byte(`{"timeFormat":"24h","rowsPerPage":50,"notifications":{"enabled":true,"events":["run_failed"]}}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"bogus":1}`))
	f.Add([]byte(`{"timeZone":"Europe/Berlin"}`))
	f.Add([]byte(`{"timeZone":"../../etc/passwd"}`))
	f.Add([]byte(`{"rowsPerPage":"25"}`))
	f.Add([]byte(`{"theme":"dark"} {}`))
	f.Add([]byte(`{"notifications":{"events":["needs_you","needs_you","run_finished","run_failed"]}}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		p, err := decodePreferences(data)
		if err != nil {
			return
		}
		// A document that decoded is a document that validates.
		if err := p.validate(); err != nil {
			t.Fatalf("decoded but invalid: %v", err)
		}
		// Every field is inside its list, or the default that stands in
		// for an unset one.
		eff := p.Effective()
		if !slices.Contains(timeFormats, eff.TimeFormat) {
			t.Fatalf("time format %q", eff.TimeFormat)
		}
		if !slices.Contains(dateFormats, eff.DateFormat) {
			t.Fatalf("date format %q", eff.DateFormat)
		}
		if !slices.Contains(numberFormats, eff.NumberFormat) {
			t.Fatalf("number format %q", eff.NumberFormat)
		}
		if !slices.Contains(timesInLists, eff.TimesInLists) {
			t.Fatalf("times in lists %q", eff.TimesInLists)
		}
		if !slices.Contains(themes, eff.Theme) {
			t.Fatalf("theme %q", eff.Theme)
		}
		if !slices.Contains(startPages, eff.StartPage) {
			t.Fatalf("start page %q", eff.StartPage)
		}
		if !slices.Contains(rowsPerChoices, eff.RowsPerPage) {
			t.Fatalf("rows per page %d", eff.RowsPerPage)
		}
		if eff.TimeZone != "browser" && eff.TimeZone != "UTC" {
			if len(eff.TimeZone) > 64 || !zoneRE.MatchString(eff.TimeZone) {
				t.Fatalf("zone %q", eff.TimeZone)
			}
		}
		for _, e := range eff.Notifications.Events {
			if !slices.Contains(notifyEvents, e) {
				t.Fatalf("notice event %q", e)
			}
		}
		// The effective document survives a round trip over JSON
		// unchanged: what a page reads is what a later page reads.
		b, err := json.Marshal(eff)
		if err != nil {
			t.Fatal(err)
		}
		again, err := decodePreferences(b)
		if err != nil {
			t.Fatalf("round trip: %v", err)
		}
		if got := again.Effective(); !reflect.DeepEqual(got, eff) {
			t.Fatalf("round trip: %+v, want %+v", got, eff)
		}
	})
}
