package control

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// putHeaders are the headers a signed-in write from the UI carries: JSON,
// and the same-origin Origin the CSRF check wants.
func putHeaders() map[string]string {
	return map[string]string{"Content-Type": "application/json", "Origin": "http://" + host}
}

// prefsRev decodes one answer's revision.
func prefsRev(t *testing.T, rec *httptest.ResponseRecorder) int {
	t.Helper()
	var out prefsOut
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("answer: %v (%q)", err, rec.Body.String())
	}
	return out.Rev
}

func TestPreferencesGetDefaults(t *testing.T) {
	ts := newTestServer(t)
	rec := ts.raw(http.MethodGet, "/api/preferences", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET: %d %q", rec.Code, rec.Body.String())
	}
	var out prefsOut
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Rev != 0 {
		t.Errorf("a fresh read carries rev %d, want 0", out.Rev)
	}
	want := Preferences{
		TimeFormat: "auto", DateFormat: "auto", TimeZone: "browser",
		NumberFormat: "auto", TimesInLists: "relative", Theme: "system",
		RowsPerPage: defRowsPerPage, StartPage: defStartPage,
		Notifications: Notifications{Events: []string{}},
	}
	if !reflect.DeepEqual(out.Preferences, want) {
		t.Errorf("defaults: %+v, want %+v", out.Preferences, want)
	}
}

func TestPreferencesNeedsASession(t *testing.T) {
	ts := newTestServer(t)
	anon := &testServer{t: t, s: ts.s}
	rec := anon.raw(http.MethodGet, "/api/preferences", "", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("GET without a session: %d", rec.Code)
	}
	rec = anon.raw(http.MethodPut, "/api/preferences", `{"rev":0,"theme":"dark"}`,
		map[string]string{"Content-Type": "application/json"})
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("PUT without a session: %d", rec.Code)
	}
}

func TestPreferencesNeedsSameOrigin(t *testing.T) {
	ts := newTestServer(t)
	// A signed-in write from another origin is refused: the session alone
	// does not make a change.
	rec := ts.raw(http.MethodPut, "/api/preferences", `{"rev":0,"theme":"dark"}`,
		map[string]string{"Content-Type": "application/json", "Origin": "http://evil.example"})
	if rec.Code != http.StatusForbidden {
		t.Errorf("PUT from another origin: %d", rec.Code)
	}
}

func TestPreferencesSetAndRead(t *testing.T) {
	ts := newTestServer(t)
	body := `{"rev":0,"timeFormat":"24h","dateFormat":"iso","timeZone":"Europe/Berlin",` +
		`"numberFormat":"de","timesInLists":"exact","theme":"dark","rowsPerPage":50,` +
		`"startPage":"runs","notifications":{"enabled":true,"events":["needs_you","run_finished"]}}`
	rec := ts.raw(http.MethodPut, "/api/preferences", body, putHeaders())
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT: %d %q", rec.Code, rec.Body.String())
	}
	if rev := prefsRev(t, rec); rev != 1 {
		t.Errorf("the first write carries rev %d, want 1", rev)
	}
	var out prefsOut
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	var want Preferences
	if err := json.Unmarshal([]byte(`{"timeFormat":"24h","dateFormat":"iso","timeZone":"Europe/Berlin",`+
		`"numberFormat":"de","timesInLists":"exact","theme":"dark","rowsPerPage":50,`+
		`"startPage":"runs","notifications":{"enabled":true,"events":["needs_you","run_finished"]}}`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(out.Preferences, want) {
		t.Errorf("PUT answered %+v, want %+v", out.Preferences, want)
	}
	// A read answers the same document back, at the same revision, and the
	// file holds it.
	rec = ts.raw(http.MethodGet, "/api/preferences", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET: %d", rec.Code)
	}
	var again prefsOut
	if err := json.Unmarshal(rec.Body.Bytes(), &again); err != nil {
		t.Fatal(err)
	}
	if again.Rev != 1 || !reflect.DeepEqual(again.Preferences, want) {
		t.Errorf("GET answered %+v at rev %d, want %+v at rev 1", again.Preferences, again.Rev, want)
	}
	if _, err := os.ReadFile(ts.s.preferencesPath()); err != nil {
		t.Errorf("the preferences file was not written: %v", err)
	}
}

// TestPreferencesRevConflict is the guard two tabs need: a write carries
// the revision the last read answered, and a write at an old (or a future)
// revision is refused with 409 and changes nothing.
func TestPreferencesRevConflict(t *testing.T) {
	ts := newTestServer(t)
	rec := ts.raw(http.MethodPut, "/api/preferences", `{"rev":0,"theme":"dark"}`, putHeaders())
	if rec.Code != http.StatusOK {
		t.Fatalf("first PUT: %d %q", rec.Code, rec.Body.String())
	}
	// Tab B still holds rev 0: its write is refused.
	rec = ts.raw(http.MethodPut, "/api/preferences", `{"rev":0,"theme":"light"}`, putHeaders())
	if rec.Code != http.StatusConflict {
		t.Errorf("stale rev: %d %q", rec.Code, rec.Body.String())
	}
	// A rev from the future is refused the same way.
	rec = ts.raw(http.MethodPut, "/api/preferences", `{"rev":5,"theme":"light"}`, putHeaders())
	if rec.Code != http.StatusConflict {
		t.Errorf("future rev: %d %q", rec.Code, rec.Body.String())
	}
	// The refused writes changed nothing.
	rec = ts.raw(http.MethodGet, "/api/preferences", "", nil)
	var out prefsOut
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Rev != 1 || out.Theme != "dark" {
		t.Errorf("after the refusals: rev %d theme %q", out.Rev, out.Theme)
	}
	// Tab B reads again, repeats its change at the fresh revision, and it
	// lands: that is the retry the client makes once.
	rec = ts.raw(http.MethodPut, "/api/preferences", `{"rev":1,"theme":"light"}`, putHeaders())
	if rec.Code != http.StatusOK {
		t.Fatalf("retry at the fresh rev: %d %q", rec.Code, rec.Body.String())
	}
	if rev := prefsRev(t, rec); rev != 2 {
		t.Errorf("the retry carries rev %d, want 2", rev)
	}
	// A write without a rev, or with a null one, is refused: the revision
	// is not optional.
	rec = ts.raw(http.MethodPut, "/api/preferences", `{"theme":"dark"}`, putHeaders())
	if rec.Code != http.StatusBadRequest {
		t.Errorf("PUT without a rev: %d %q", rec.Code, rec.Body.String())
	}
	rec = ts.raw(http.MethodPut, "/api/preferences", `{"rev":null,"theme":"dark"}`, putHeaders())
	if rec.Code != http.StatusBadRequest {
		t.Errorf("PUT with a null rev: %d %q", rec.Code, rec.Body.String())
	}
}

// TestPreferencesReplaceWhole checks the contract the pages rely on: a PUT
// stores the document it is given, whole. A field the body leaves out goes
// back to its default - the UI always sends the full object.
func TestPreferencesReplaceWhole(t *testing.T) {
	ts := newTestServer(t)
	rec := ts.raw(http.MethodPut, "/api/preferences", `{"rev":0,"timeFormat":"24h","rowsPerPage":100}`, putHeaders())
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT: %d %q", rec.Code, rec.Body.String())
	}
	rec = ts.raw(http.MethodPut, "/api/preferences", `{"rev":1,"theme":"dark"}`, putHeaders())
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT: %d %q", rec.Code, rec.Body.String())
	}
	rec = ts.raw(http.MethodGet, "/api/preferences", "", nil)
	var out prefsOut
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Theme != "dark" || out.TimeFormat != "auto" || out.RowsPerPage != defRowsPerPage {
		t.Errorf("after a partial PUT: %+v", out.Preferences)
	}
}

func TestPreferencesAcceptsZones(t *testing.T) {
	ts := newTestServer(t)
	rev := 0
	for _, zone := range []string{"UTC", "browser", "Europe/Berlin", "America/New_York", "Asia/Tokyo"} {
		rec := ts.raw(http.MethodPut, "/api/preferences", `{"rev":`+strconv.Itoa(rev)+`,"timeZone":"`+zone+`"}`, putHeaders())
		if rec.Code != http.StatusOK {
			t.Errorf("zone %q: %d %q", zone, rec.Code, rec.Body.String())
			continue
		}
		rev = prefsRev(t, rec)
	}
}

func TestPreferencesRefuse(t *testing.T) {
	ts := newTestServer(t)
	cases := []struct{ name, body string }{
		{"unknown key", `{"rev":0,"bogus":true}`},
		{"unknown nested key", `{"rev":0,"notifications":{"bogus":1}}`},
		{"bad time format", `{"rev":0,"timeFormat":"24-hour"}`},
		{"bad date format", `{"rev":0,"dateFormat":"ddmmyyyy"}`},
		{"unknown zone", `{"rev":0,"timeZone":"Mars/Olympus_Mons"}`},
		{"zone too long", `{"rev":0,"timeZone":"` + strings.Repeat("A", 100) + `"}`},
		{"zone path shape", `{"rev":0,"timeZone":"../../etc/passwd"}`},
		{"bad number format", `{"rev":0,"numberFormat":"fr"}`},
		{"bad times in lists", `{"rev":0,"timesInLists":"absolute"}`},
		{"old theme name", `{"rev":0,"theme":"graphite"}`},
		{"bad rows per page", `{"rev":0,"rowsPerPage":30}`},
		{"bad start page", `{"rev":0,"startPage":"billing"}`},
		{"bad notice event", `{"rev":0,"notifications":{"events":["bogus"]}}`},
		{"wrong type", `{"rev":0,"rowsPerPage":"25"}`},
		{"trailing data", `{"rev":0,"theme":"dark"} {}`},
		{"not an object", `[1,2,3]`},
	}
	for _, tc := range cases {
		rec := ts.raw(http.MethodPut, "/api/preferences", tc.body, putHeaders())
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %q", tc.name, rec.Code, rec.Body.String())
		}
	}
	// None of the refusals stored anything: a read still answers the
	// defaults, at the revision it started at.
	rec := ts.raw(http.MethodGet, "/api/preferences", "", nil)
	var out prefsOut
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Rev != 0 || out.TimeFormat != "auto" || out.Theme != "system" || out.RowsPerPage != defRowsPerPage {
		t.Errorf("a refused PUT changed the stored document: %+v", out)
	}
}

// TestPreferencesSurviveARestart stores preferences, starts a second
// Control Center over the same directory, and reads them back: the phone
// and the next browser get the same settings.
func TestPreferencesSurviveARestart(t *testing.T) {
	ts := newTestServer(t)
	rec := ts.raw(http.MethodPut, "/api/preferences",
		`{"rev":0,"timeFormat":"12h","timeZone":"America/New_York","rowsPerPage":10}`, putHeaders())
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT: %d %q", rec.Code, rec.Body.String())
	}
	cfg, lib := ConfigPaths(ts.dir)
	s2, err := NewServer(cfg, lib, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	endLogs(t, s2)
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
	var out prefsOut
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Rev != 1 || out.TimeFormat != "12h" || out.TimeZone != "America/New_York" || out.RowsPerPage != 10 {
		t.Errorf("after restart: rev %d %+v", out.Rev, out.Preferences)
	}
}

// FuzzPreferences feeds the preferences decoder whatever a browser could
// send. The answer is either a refusal or a document the pages can read:
// every field inside its list, the zone known to the database, and the
// effective document stable through a round trip over JSON.
func FuzzPreferences(f *testing.F) {
	f.Add([]byte(`{"rev":0,"timeFormat":"24h","rowsPerPage":50,"notifications":{"enabled":true,"events":["run_failed"]}}`))
	f.Add([]byte(`{"rev":3}`))
	f.Add([]byte(`{"bogus":1}`))
	f.Add([]byte(`{"rev":0,"timeZone":"Europe/Berlin"}`))
	f.Add([]byte(`{"rev":0,"timeZone":"../../etc/passwd"}`))
	f.Add([]byte(`{"rev":0,"rowsPerPage":"25"}`))
	f.Add([]byte(`{"rev":0,"theme":"dark"} {}`))
	f.Add([]byte(`{"rev":null,"theme":"dark"}`))
	f.Add([]byte(`{"rev":0,"notifications":{"events":["needs_you","needs_you","run_finished","run_failed"]}}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		put, err := decodePreferences(data)
		if err != nil {
			return
		}
		// A document that decoded carries a revision and validates.
		if put.Rev == nil {
			t.Fatal("decoded without a rev")
		}
		if err := put.validate(); err != nil {
			t.Fatalf("decoded but invalid: %v", err)
		}
		// Every field is inside its list, or the default that stands in
		// for an unset one.
		eff := put.Effective()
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
		b, err := json.Marshal(prefsOut{Rev: *put.Rev, Preferences: eff})
		if err != nil {
			t.Fatal(err)
		}
		again, err := decodePreferences(b)
		if err != nil {
			t.Fatalf("round trip: %v", err)
		}
		if *again.Rev != *put.Rev {
			t.Fatalf("round trip rev: %d, want %d", *again.Rev, *put.Rev)
		}
		if got := again.Effective(); !reflect.DeepEqual(got, eff) {
			t.Fatalf("round trip: %+v, want %+v", got, eff)
		}
	})
}
