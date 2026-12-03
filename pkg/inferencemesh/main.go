package inferencemesh

import (
	"bytes"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

type Config struct {
	Site, Model, Revision, BackendModel, WorkerHost string
	WorkerPort, Slots                               int
	PublicAddr, PeerAddr, PeerURL, PeerDNS          string
	CertFile, KeyFile, CAFile                       string
	PublicTokenFile, OscarAuthURL                   string
}

type capacity struct {
	Model, Revision string
	Free            int
}

type router struct {
	Config
	pool          pool
	token         string
	local         *http.Client
	remote        *http.Client
	mu            sync.Mutex
	peer          sample // free slots and receive time of last matching advertisement
	remoteFlights int
}

func client(t *tls.Config) *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: t, DialContext: (&net.Dialer{Timeout: time.Second}).DialContext,
			TLSHandshakeTimeout: 2 * time.Second, ResponseHeaderTimeout: 15 * time.Second,
			IdleConnTimeout: 30 * time.Second, MaxIdleConnsPerHost: 8,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func every(fn func()) {
	for {
		fn()
		time.Sleep(interval)
	}
}

func (s *router) pollPeer() {
	ctx, cancel := context.WithTimeout(context.Background(), probe)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", s.PeerURL+"/capacity", nil)
	resp, err := s.remote.Do(req)
	var snap sample
	if err == nil {
		defer resp.Body.Close()
		var adv capacity
		if resp.StatusCode == 200 && json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&adv) == nil &&
			adv.Model == s.Model && adv.Revision == s.Revision && adv.Free > 0 {
			snap = sample{adv.Free, time.Now()}
		}
	}
	s.mu.Lock()
	s.peer = snap
	s.mu.Unlock()
}

func (s *router) takePeer() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Since(s.peer.at) >= ttl || s.peer.running <= s.remoteFlights {
		return false
	}
	s.remoteFlights++
	return true
}

func (s *router) authorize(r *http.Request) int {
	bearer := r.Header.Get("Authorization")
	if !strings.HasPrefix(bearer, "Bearer ") || len(bearer) <= 7 {
		return http.StatusUnauthorized
	}
	if s.token != "" {
		if subtle.ConstantTimeCompare([]byte(bearer[7:]), []byte(s.token)) == 1 {
			return 200
		}
		return http.StatusUnauthorized
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", s.OscarAuthURL, nil)
	req.Header.Set("Authorization", bearer)
	resp, err := s.local.Do(req)
	if err != nil {
		return 503
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 200, 401, 403:
		return resp.StatusCode
	default:
		return 503
	}
}

func (s *router) inference(w http.ResponseWriter, r *http.Request, delegated bool) {
	if r.Method != "POST" || (r.URL.Path != "/v1/completions" && r.URL.Path != "/v1/chat/completions") || r.URL.RawQuery != "" {
		http.NotFound(w, r)
		return
	}
	if delegated {
		if r.Header.Get("X-Oscar-Revision") != s.Revision {
			http.Error(w, "model revision mismatch", 409)
			return
		}
	} else if code := s.authorize(r); code != 200 {
		http.Error(w, http.StatusText(code), code)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		http.Error(w, "invalid or oversized request", 413)
		return
	}
	var fields map[string]json.RawMessage
	var model string
	if json.Unmarshal(body, &fields) != nil || json.Unmarshal(fields["model"], &model) != nil || model != s.Model {
		http.Error(w, "unknown or missing model", 400)
		return
	}
	addr, _ := s.pool.choose(true)
	var target string
	transport := s.local.Transport
	if addr != "" {
		defer s.pool.release(addr)
		target = "http://" + addr
		if s.BackendModel != "" && s.BackendModel != model {
			fields["model"], _ = json.Marshal(s.BackendModel)
			body, _ = json.Marshal(fields)
		}
	} else if !delegated && s.takePeer() {
		target, transport = s.PeerURL, s.remote.Transport
		defer func() {
			s.mu.Lock()
			s.remoteFlights--
			s.mu.Unlock()
		}()
	} else {
		w.Header().Set("Retry-After", "1")
		http.Error(w, "no ready model capacity", http.StatusServiceUnavailable)
		return
	}
	u, _ := url.Parse(target)
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	proxy := httputil.ReverseProxy{
		Transport: transport, FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(u)
			pr.Out.Host = u.Host
			pr.Out.Header = http.Header{"Content-Type": {"application/json"}}
			if addr == "" {
				pr.Out.Header.Set("X-Oscar-Revision", s.Revision)
			}
			pr.Out.Body = io.NopCloser(bytes.NewReader(body))
			pr.Out.ContentLength = int64(len(body))
			pr.Out.GetBody = nil // Never replay an admitted POST.
		},
		ModifyResponse: func(resp *http.Response) error {
			if addr != "" {
				resp.Header.Set("X-Oscar-Site", s.Site)
			}
			resp.Header.Del("Set-Cookie")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			http.Error(w, "inference upstream unavailable", 502)
		},
	}
	proxy.ServeHTTP(w, r.WithContext(ctx))
}

func (s *router) peerHandler(w http.ResponseWriter, r *http.Request) {
	if s.PeerDNS == "" || r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || r.TLS.PeerCertificates[0].VerifyHostname(s.PeerDNS) != nil {
		http.Error(w, "peer not authorized", 403)
		return
	}
	if r.Method == "GET" && r.URL.Path == "/capacity" {
		_, n := s.pool.choose(false)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(capacity{s.Model, s.Revision, n})
		return
	}
	s.inference(w, r, true)
}

func secureURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && u.Fragment == ""
}

func Run(c Config) error {
	if c.Site == "" || c.Model == "" || c.Revision == "" || c.WorkerHost == "" || c.Slots < 1 ||
		c.WorkerPort < 1 || c.WorkerPort > 65535 || c.PublicAddr == "" || c.PeerAddr == "" ||
		(c.PeerURL != "" && (!secureURL(c.PeerURL) || c.PeerDNS == "")) || (c.OscarAuthURL != "" && !secureURL(c.OscarAuthURL)) ||
		(c.OscarAuthURL == "") == (c.PublicTokenFile == "") {
		return errors.New("invalid site, workload, peer or authorization configuration")
	}
	pem, err := os.ReadFile(c.CAFile)
	if err != nil {
		return err
	}
	ca := x509.NewCertPool()
	if !ca.AppendCertsFromPEM(pem) {
		return errors.New("invalid service CA")
	}
	cert, err := tls.LoadX509KeyPair(c.CertFile, c.KeyFile)
	if err != nil {
		return err
	}
	mtls := &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: ca, Certificates: []tls.Certificate{cert}, ServerName: c.PeerDNS}
	s := router{Config: c, pool: pool{slots: c.Slots, flights: map[string]int{}}, local: client(nil), remote: client(mtls)}
	if c.PublicTokenFile != "" {
		b, err := os.ReadFile(c.PublicTokenFile)
		if err != nil {
			return err
		}
		s.token = strings.TrimSpace(string(b))
		if len(s.token) < 32 {
			return errors.New("lab credential too short")
		}
	}
	go every(func() { s.pool.refresh(context.Background(), s.local, c.WorkerHost, c.WorkerPort) })
	if c.PeerURL != "" {
		go every(s.pollPeer)
	}
	pub := http.NewServeMux()
	pub.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
	pub.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { s.inference(w, r, false) })
	server := func(addr string, h http.Handler) *http.Server {
		return &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
			WriteTimeout: 125 * time.Second, IdleTimeout: 30 * time.Second}
	}
	peer := server(c.PeerAddr, http.HandlerFunc(s.peerHandler))
	peer.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS13, ClientCAs: ca, ClientAuth: tls.RequireAndVerifyClientCert, Certificates: []tls.Certificate{cert}}
	errs := make(chan error, 2)
	go func() { errs <- peer.ListenAndServeTLS("", "") }()
	go func() { errs <- server(c.PublicAddr, pub).ListenAndServe() }()
	return <-errs
}

// RunFile starts the router mode of the OSCAR binary.
func RunFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var c Config
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil {
		return err
	}
	return Run(c)
}
