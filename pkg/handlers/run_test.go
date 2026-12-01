package handlers

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/grycap/oscar/v4/pkg/backends"
	"github.com/grycap/oscar/v4/pkg/testsupport"
	"github.com/grycap/oscar/v4/pkg/types"
	"github.com/grycap/oscar/v4/pkg/utils/auth"
	k8serr "k8s.io/apimachinery/pkg/api/errors"
	testclient "k8s.io/client-go/kubernetes/fake"
)

var (
	testMinIOProviderRun types.MinIOProvider = types.MinIOProvider{
		Endpoint:  "http://minio.minio:30300",
		Verify:    true,
		AccessKey: "minio",
		SecretKey: "ZjhhMWZk",
		Region:    "us-east-1",
	}

	testConfigValidRun types.Config = types.Config{
		MinIOProvider: &testMinIOProviderRun,
	}
)

func TestMakeRunHandler(t *testing.T) {

	scenarios := []struct {
		name        string
		returnError bool
		errType     string
	}{
		//{"Valid service test", false, ""},
		{"Service Not Found test", true, "404"},
		{"Internal Server Error test", true, "500"},
		{"Bad token: split token", true, "splitErr"},
		{"Bad token: diff service token", true, "diffErr"},
	}
	for _, s := range scenarios {
		back := backends.MakeFakeSyncBackend()
		back.Services = []*types.Service{{
			Name:  "testName",
			Token: "11e387cf727630d899925d57fceb4578f478c44be6cde0ae3fe886d8be513acf",
		}}
		http.DefaultClient.Timeout = 400 * time.Second
		r := gin.Default()
		r.POST("/run/:serviceName", MakeRunHandler(&testConfigValidRun, back))

		t.Run(s.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			serviceName := "testName"

			req, _ := http.NewRequest("POST", "/run/"+serviceName, nil)
			req.Header.Set("Authorization", "Bearer 11e387cf727630d899925d57fceb4578f478c44be6cde0ae3fe886d8be513acf")

			if s.returnError {
				switch s.errType {
				case "404":
					back.AddError("ListServicesByName", k8serr.NewGone("Not Found")) //nolint:staticcheck // handlers rely on IsGone, which matches StatusReasonGone
				case "500":
					err := errors.New("Not found")
					back.AddError("ListServicesByName", k8serr.NewInternalError(err))
				case "splitErr":
					req.Header.Set("Authorization", "11e387cf727630d899925d57fceb4578f478c44be6cde0ae3fe886d8be513acf")
				case "diffErr":
					req.Header.Set("Authorization", "Bearer 11e387cf727630d899925d57fceb4578f478c44be6cde0ae3fe886d8be513dfg")
				}
			}

			r.ServeHTTP(w, req)
			if s.returnError {

				if s.errType == "splitErr" || s.errType == "diffErr" {
					if w.Code != http.StatusUnauthorized {
						t.Errorf("expecting code %d, got %d", http.StatusUnauthorized, w.Code)
					}
				}

				if s.errType == "404" && w.Code != http.StatusNotFound {
					t.Errorf("expecting code %d, got %d", http.StatusNotFound, w.Code)
				}

				if s.errType == "500" && w.Code != http.StatusInternalServerError {
					t.Errorf("expecting code %d, got %d", http.StatusInternalServerError, w.Code)
				}

			} else {
				if w.Code != http.StatusOK {
					t.Errorf("expecting code %d, got %d", http.StatusOK, w.Code)
				}
			}
		})
	}
}

func TestMakeRunHandlerOIDCPath(t *testing.T) {
	testsupport.SkipIfCannotListen(t)

	back := backends.MakeFakeBackend()
	kubeClientset := testclient.NewSimpleClientset()
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, hreq *http.Request) {
		fmt.Println("hreq.URL.Path:", hreq.URL.Path)
		if hreq.URL.Path != "/input" && hreq.URL.Path != "/output" && !strings.HasPrefix(hreq.URL.Path, "/minio/admin/v3/") {
			t.Errorf("Unexpected path in request, got: %s", hreq.URL.Path)
		}
		if hreq.URL.Path == "/minio/admin/v3/info" {
			rw.WriteHeader(http.StatusOK)
			_, _ = rw.Write([]byte(`{"Mode": "local", "Region": "us-east-1"}`))
		} else {
			rw.WriteHeader(http.StatusOK)
			_, _ = rw.Write([]byte(`{"status": "success"}`))
		}
	}))
	rawToken := "11e387cf727630d899925d57fceb4578f478c44be6cde0ae3fe886d8be513acf"
	svc := &types.Service{
		Name:  "hello",
		Token: rawToken,
		CPU:   "2.0",
		StorageProviders: &types.StorageProviders{
			MinIO: map[string]*types.MinIOProvider{types.DefaultProvider: {
				Region:    "us-east-1",
				Endpoint:  server.URL,
				AccessKey: "ak",
				SecretKey: "sk"}},
		},
		Owner:        "somelonguid@egi.eu",
		AllowedUsers: []string{}}
	back.Services = []*types.Service{svc}
	back.ProxyDirector = func(req *http.Request) {
		req.URL.Scheme = "http"
		req.URL.Host = server.Listener.Addr().String()
		req.URL.Path = "/input"
		req.Host = req.URL.Host
	}
	cfg := types.Config{
		MinIOProvider: &types.MinIOProvider{
			Region:    "us-east-1",
			Endpoint:  server.URL,
			AccessKey: "ak",
			SecretKey: "sk",
		},
	}

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("uidOrigin", "somelonguid@egi.eu")
		c.Set("multitenancyConfig", auth.NewMultitenancyConfig(kubeClientset, "somelonguid@egi.eu"))
	})
	r.POST("/run/:serviceName", MakeRunHandler(&cfg, back))

	req := httptest.NewRequest(http.MethodPost, "/run/hello", nil)
	req.Header.Set("Authorization", "Bearer "+rawToken)

	resp := &closeNotifierRecorder{ResponseRecorder: httptest.NewRecorder()}
	r.ServeHTTP(resp, req)
	defer server.Close()

	if resp.Code != http.StatusOK {
		t.Fatalf("expected 200 from proxied request, got %d", resp.Code)
	}
}

func TestMakeRunHandlerUnauthorized(t *testing.T) {
	testsupport.SkipIfCannotListen(t)

	back := backends.MakeFakeBackend()
	kubeClientset := testclient.NewSimpleClientset()
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, hreq *http.Request) {
		if hreq.URL.Path != "/input" && hreq.URL.Path != "/output" && !strings.HasPrefix(hreq.URL.Path, "/minio/admin/v3/") {
			t.Errorf("Unexpected path in request, got: %s", hreq.URL.Path)
		}
		if hreq.URL.Path == "/minio/admin/v3/info" {
			rw.WriteHeader(http.StatusOK)
			_, _ = rw.Write([]byte(`{"Mode": "local", "Region": "us-east-1"}`))
		} else {
			rw.WriteHeader(http.StatusOK)
			_, _ = rw.Write([]byte(`{"status": "success"}`))
		}
	}))
	svc := &types.Service{
		Token: "11e387cf727630d899925d57fceb4578f478c44be6cde0ae3fe886d8be513acf",
		CPU:   "2.0",
		StorageProviders: &types.StorageProviders{
			MinIO: map[string]*types.MinIOProvider{types.DefaultProvider: {
				Region:    "us-east-1",
				Endpoint:  server.URL,
				AccessKey: "ak",
				SecretKey: "sk"}},
		},
		Owner:        "somelonguid@egi.eu",
		AllowedUsers: []string{}}
	back.Services = []*types.Service{svc}

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("uidOrigin", "somelonguid@egi.eu")
		c.Set("multitenancyConfig", auth.NewMultitenancyConfig(kubeClientset, "somelonguid@egi.eu"))
		c.Next()
	})

	r.POST("/run/:serviceName", MakeRunHandler(&testConfigValidRun, back))

	req := httptest.NewRequest(http.MethodPost, "/run/hello", nil)
	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, req)
	defer server.Close()

	if resp.Code != http.StatusUnauthorized {
		t.Fatalf("expected unauthorized status, got %d", resp.Code)
	}
}

func TestMakeRunHandlerWithServiceToken(t *testing.T) {
	testsupport.SkipIfCannotListen(t)

	back := backends.MakeFakeBackend()
	kubeClientset := testclient.NewSimpleClientset()
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, hreq *http.Request) {
		if hreq.URL.Path != "/input" && hreq.URL.Path != "/output" && !strings.HasPrefix(hreq.URL.Path, "/minio/admin/v3/") {
			t.Errorf("Unexpected path in request, got: %s", hreq.URL.Path)
		}
		if hreq.URL.Path == "/minio/admin/v3/info" {
			rw.WriteHeader(http.StatusOK)
			_, _ = rw.Write([]byte(`{"Mode": "local", "Region": "us-east-1"}`))
		} else {
			rw.WriteHeader(http.StatusOK)
			_, _ = rw.Write([]byte(`{"status": "success"}`))
		}
	}))
	svc := &types.Service{
		Name:  "hello",
		Token: "11e387cf727630d899925d57fceb4578f478c44be6cde0ae3fe886d8be513acf",
		CPU:   "2.0",
		StorageProviders: &types.StorageProviders{
			MinIO: map[string]*types.MinIOProvider{types.DefaultProvider: {
				Region:    "us-east-1",
				Endpoint:  server.URL,
				AccessKey: "ak",
				SecretKey: "sk"}},
		},
		Owner:        "somelonguid@egi.eu",
		AllowedUsers: []string{}}
	back.Services = []*types.Service{svc}
	back.ProxyDirector = func(req *http.Request) {
		req.URL.Scheme = "http"
		req.URL.Host = server.Listener.Addr().String()
		req.URL.Path = "/input"
		req.Host = req.URL.Host
	}
	cfg := types.Config{
		MinIOProvider: &types.MinIOProvider{
			Region:    "us-east-1",
			Endpoint:  server.URL,
			AccessKey: "ak",
			SecretKey: "sk",
		},
	}

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("uidOrigin", "somelonguid@egi.eu")
		c.Set("multitenancyConfig", auth.NewMultitenancyConfig(kubeClientset, "somelonguid@egi.eu"))
	})
	r.POST("/run/:serviceName", MakeRunHandler(&cfg, back))

	req := httptest.NewRequest(http.MethodPost, "/run/hello", nil)
	req.Header.Set("Authorization", "Bearer "+svc.Token)

	resp := &closeNotifierRecorder{ResponseRecorder: httptest.NewRecorder()}
	r.ServeHTTP(resp, req)

	if resp.Code != http.StatusOK {
		t.Fatalf("expected 200 from proxied request, got %d", resp.Code)
	}
}

type closeNotifierRecorder struct {
	*httptest.ResponseRecorder
}

func (c *closeNotifierRecorder) CloseNotify() <-chan bool {
	ch := make(chan bool, 1)
	return ch
}

func TestRunProxyModes(t *testing.T) {
	const payload = "%PDF\x00\xff"
	token := strings.Repeat("a", 64)
	for _, mode := range []string{"http", "script", ""} {
		t.Run("mode="+mode, func(t *testing.T) {
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil || string(body) != payload || r.Header.Get("Content-Type") != "application/pdf" {
					t.Error("proxy changed request payload or content type")
				}
				auth, cookie := "Bearer "+token, "session=test"
				if mode == "http" {
					auth, cookie = "", ""
				}
				if r.Header.Get("Authorization") != auth || r.Header.Get("Cookie") != cookie {
					t.Error("unexpected forwarded credentials")
				}
				w.Header().Set("Content-Type", "text/markdown")
				w.WriteHeader(http.StatusAccepted)
				if _, err := fmt.Fprint(w, "# Result"); err != nil {
					t.Errorf("writing backend response: %v", err)
				}
			}))
			defer backend.Close()
			back := backends.MakeFakeSyncBackend()
			svc := &types.Service{Name: "anydoc", Token: token}
			svc.Synchronous.Mode = mode
			back.Services = []*types.Service{svc}
			back.ProxyDirector = func(r *http.Request) { r.URL.Scheme = "http"; r.URL.Host = strings.TrimPrefix(backend.URL, "http://") }
			router := gin.New()
			router.POST("/run/:serviceName", MakeRunHandler(&testConfigValidRun, back))
			req := httptest.NewRequestWithContext(t.Context(), "POST", "/run/anydoc", strings.NewReader(payload))
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Cookie", "session=test")
			req.Header.Set("Content-Type", "application/pdf")
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			if w.Code != http.StatusAccepted || w.Header().Get("Content-Type") != "text/markdown" || w.Body.String() != "# Result" {
				t.Fatal("proxy changed backend response", w.Code, w.Body.String())
			}
		})
	}
}
