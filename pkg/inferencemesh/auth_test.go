package inferencemesh

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOscarAuthorizesEachRequest(t *testing.T) {
	var status atomic.Int32
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.RequestURI() != "/system/services/stories/auth" ||
			r.Header.Get("Authorization") != "Bearer caller" || r.Header.Get("Cookie") != "" ||
			r.Header.Get("X-Forwarded-Uri") != "" {
			t.Errorf("unexpected OSCAR authorization request")
		}
		w := httptest.NewRecorder()
		w.WriteHeader(int(status.Load()))
		return w.Result(), nil
	})
	s := router{Config: Config{OscarAuthURL: "https://oscar.example.org/system/services/stories/auth"}, local: &http.Client{Transport: transport}}
	req := httptest.NewRequest("POST", "/v1/completions", nil)
	req.Header.Set("Authorization", "Bearer caller")
	req.Header.Set("Cookie", "do-not-forward=value")
	req.Header.Set("X-Forwarded-Uri", "/ignored")
	for _, tc := range []struct{ upstream, want int }{{200, 200}, {403, 403}, {401, 401}, {500, 503}} {
		status.Store(int32(tc.upstream))
		if got := s.authorize(req); got != tc.want {
			t.Errorf("OSCAR status %d: returned %d", tc.upstream, got)
		}
	}
}
