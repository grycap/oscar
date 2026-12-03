package inferencemesh

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLocalFirstOffloadAndNoReplay(t *testing.T) {
	var localCalls, peerCalls int
	broken := false
	local := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		localCalls++
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Fatal("caller credentials reached the worker")
		}
		if broken {
			return nil, errors.New("stream transport failed")
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("data: token\n\ndata: [DONE]\n\n"))}, nil
	})
	remote := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		peerCalls++
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("X-Oscar-Revision") != "revision" {
			t.Fatal("invalid delegated headers")
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("peer stream"))}, nil
	})
	s := router{
		Config: Config{
			Model:    "stories",
			Revision: "revision",
			PeerURL:  "https://peer.example.org"},
		token: "caller",
		local: &http.Client{
			Transport: local},
		remote: &http.Client{
			Transport: remote},
		pool: pool{
			slots: 1,
			ready: map[string]sample{
				"worker:8000": {
					0,
					time.Now()}},
			flights: map[string]int{}},
		peer: sample{
			1,
			time.Now()}}
	request := func(delegated bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/v1/completions", strings.NewReader(`{"model":"stories","stream":true}`))
		r.Header.Set("Authorization", "Bearer caller")
		r.Header.Set("Cookie", "secret=value")
		r.Header.Set("X-Oscar-Revision", "revision")
		w := httptest.NewRecorder()
		s.inference(w, r, delegated)
		return w
	}
	if w := request(false); w.Code != 200 || !strings.Contains(w.Body.String(), "[DONE]") || peerCalls != 0 {
		t.Fatal("healthy local request consulted peer or lost streaming")
	}
	s.pool.flights["worker:8000"] = 1
	if w := request(false); w.Code != 200 || peerCalls != 1 {
		t.Fatal("saturated local pool did not offload")
	}
	if w := request(true); w.Code != 503 || peerCalls != 1 {
		t.Fatal("delegated request forwarded a second time")
	}
	s.peer = sample{}
	if w := request(false); w.Code != 503 {
		t.Fatal("unavailable capacity was admitted")
	}
	delete(s.pool.flights, "worker:8000")
	broken = true
	s.peer = sample{1, time.Now()}
	if w := request(false); w.Code != 502 || peerCalls != 1 || localCalls != 2 {
		t.Fatal("failed admitted POST was replayed")
	}
}

func TestPeerIdentityAndRevocation(t *testing.T) {
	s := router{Config: Config{PeerDNS: "approved.example.org"}, pool: pool{ready: map[string]sample{}, flights: map[string]int{}}}
	for _, tc := range []struct {
		name string
		tls  *tls.ConnectionState
		want int
	}{
		{"missing certificate", nil, 403},
		{"unverified certificate", &tls.ConnectionState{PeerCertificates: []*x509.Certificate{{DNSNames: []string{"approved.example.org"}}}}, 403},
		{"wrong identity", &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{{}}}, PeerCertificates: []*x509.Certificate{{DNSNames: []string{"wrong.example.org"}}}}, 403},
		{
			"approved identity",
			&tls.ConnectionState{
				VerifiedChains: [][]*x509.Certificate{
					{
						{}}},
				PeerCertificates: []*x509.Certificate{
					{
						DNSNames: []string{
							"approved.example.org"}}}},
			200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "https://site.example.org/capacity", nil)
			r.TLS = tc.tls
			w := httptest.NewRecorder()
			s.peerHandler(w, r)
			if w.Code != tc.want {
				t.Fatalf("status=%d", w.Code)
			}
		})
	}
	s.PeerDNS = ""
	r := httptest.NewRequest("GET", "https://site.example.org/capacity", nil)
	r.TLS = &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{{}}}, PeerCertificates: []*x509.Certificate{{DNSNames: []string{"approved.example.org"}}}}
	w := httptest.NewRecorder()
	s.peerHandler(w, r)
	if w.Code != 403 {
		t.Fatal("revoked peer remained authorized")
	}
}
