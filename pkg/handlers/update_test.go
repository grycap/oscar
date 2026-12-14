package handlers

import (
	"crypto/rand"
	"crypto/rsa"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v4"
	"github.com/grycap/oscar/v4/pkg/backends"
	"github.com/grycap/oscar/v4/pkg/testsupport"
	"github.com/grycap/oscar/v4/pkg/types"
	"github.com/grycap/oscar/v4/pkg/utils/auth"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	testclient "k8s.io/client-go/kubernetes/fake"
)

func TestCreateAndUpdateRejectUnsafeMountBeforeMutation(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodPut} {
		for _, options := range []string{"--rc", "--rc-addr=0.0.0.0:5572", "--config /tmp/config", "--buffer-size --rc"} {
			t.Run(method+"/"+options, func(t *testing.T) {
				back := backends.MakeFakeBackend()
				r := gin.New()
				cfg := &types.Config{MinIOProvider: &types.MinIOProvider{}}
				client := testclient.NewSimpleClientset()
				if method == http.MethodPost {
					r.POST("/system/services", MakeCreateHandler(cfg, client, back))
				} else {
					back.Service = &types.Service{Name: "svc"}
					r.PUT("/system/services", MakeUpdateHandler(cfg, client, back))
				}
				body := fmt.Sprintf(`{"name":"svc","image":"img","script":"echo test","mount":{"storage_provider":"minio.default","path":"notebook","options":%q}}`, options)
				resp := httptest.NewRecorder()
				r.ServeHTTP(resp, httptest.NewRequest(method, "/system/services", strings.NewReader(body)))
				if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), "mount option") {
					t.Fatalf("expected mount option 400, got %d: %s", resp.Code, resp.Body.String())
				}
				if back.CreatedService != nil || back.UpdatedService != nil {
					t.Fatal("invalid options reached backend")
				}
			})
		}
	}
}

func TestValidateServiceMountOptions(t *testing.T) {
	for _, tc := range []struct {
		provider string
		options  string
		valid    bool
	}{
		{"", "", true},
		{"minio.default", "", true},
		{"minio.default", "--buffer-size 128M --vfs-read-chunk-size 64M", true},
		{"webdav.default", "--timeout=30s", true},
		{"minio.default", "--rc", false},
		{"", "--read-only", false},
	} {
		if err := validateServiceMountOptions(&types.Service{Mount: types.StorageIOConfig{Provider: tc.provider, Options: tc.options}}); (err == nil) != tc.valid {
			t.Errorf("provider %q options %q: err %v; valid %t", tc.provider, tc.options, err, tc.valid)
		}
	}
}

func TestMakeUpdateHandlerRejectsForgedOwnerBeforeSecretCopy(t *testing.T) {
	back := backends.MakeFakeBackend()
	back.Service = &types.Service{Name: "svc", Owner: "owner", Namespace: "owner-ns"}
	client := testclient.NewSimpleClientset()
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("uidOrigin", "owner")
		c.Set("multitenancyConfig", auth.NewMultitenancyConfig(client, "owner"))
		c.Next()
	})
	r.PUT("/system/services", MakeUpdateHandler(&types.Config{MinIOProvider: &types.MinIOProvider{}}, client, back))
	req := httptest.NewRequest(http.MethodPut, "/system/services", strings.NewReader(`{"name":"svc","owner":"victim","image":"img","script":"echo"}`))
	req.Header.Set("Authorization", "Bearer token")
	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, req)
	if resp.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d: %s", resp.Code, resp.Body.String())
	}
	for _, action := range client.Actions() {
		if action.GetResource().Resource == "secrets" {
			t.Fatalf("foreign owner triggered secret action %s", action.GetVerb())
		}
	}
	if back.UpdatedService != nil {
		t.Fatal("forged owner updated service")
	}
}

func TestMakeUpdateHandler(t *testing.T) {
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
		Name:  "cowsay",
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
	back.Service = svc

	// and set the MinIO endpoint to the fake server
	cfg := types.Config{
		MinIOProvider: &types.MinIOProvider{
			Region:    "us-east-1",
			Endpoint:  server.URL,
			AccessKey: "ak",
			SecretKey: "sk",
		},
	}

	r := gin.Default()
	r.Use(func(c *gin.Context) {
		c.Set("uidOrigin", "somelonguid@egi.eu")
		c.Set("multitenancyConfig", auth.NewMultitenancyConfig(kubeClientset, "somelonguid@egi.eu"))
		c.Next()
	})
	r.PUT("/system/services", MakeUpdateHandler(&cfg, kubeClientset, back))

	w := httptest.NewRecorder()
	body := strings.NewReader(`
		{
			"name": "cowsay",
			"cluster_id": "oscar",
			"memory": "1Gi",
			"cpu": "1.0",
			"log_level": "CRITICAL",
			"image": "ghcr.io/grycap/cowsay",
			"script": "line1\r\nline2\r\n",
			"input": [
  			],
			"output": [
  			],
			"storage_providers": {
				"webdav": {
					"id": {
						"hostname": "` + server.URL + `",
						"login": "user",
						"password": "pass"
					}
				}
			},
			"allowed_users": []
		}
	`)
	req, _ := http.NewRequest("PUT", "/system/services", body)
	req.Header.Set("Authorization", "Bearer token")
	r.ServeHTTP(w, req)

	// Close the fake MinIO server
	defer server.Close()

	if w.Code != http.StatusNoContent {
		fmt.Println("Response body:", w.Body.String())

		fmt.Println(w.Body)
		t.Errorf("expecting code %d, got %d", http.StatusNoContent, w.Code)
	}

	if back.UpdatedService == nil {
		t.Fatal("expected backend to receive updated service, got nil")
	}
	if back.UpdatedService.Token != svc.Token {
		t.Fatalf("expected service token to be preserved on update, got %q", back.UpdatedService.Token)
	}
	if strings.Contains(back.UpdatedService.Script, "\r") {
		t.Fatalf("expected script without CR characters, got %q", back.UpdatedService.Script)
	}
	testScriptlessServices(t, r, &cfg, http.MethodPut)

}

func TestMakeUpdateHandlerDeletesRemovedUserBucketDespiteRetainPolicy(t *testing.T) {
	const isolatedBucket = "input-user1234567"
	var isolatedBucketDeleted atomic.Bool
	server := newBucketLifecycleTestServer(t, isolatedBucket, &isolatedBucketDeleted)
	defer server.Close()

	back := backends.MakeFakeBackend()
	back.Service = &types.Service{
		Name:           "svc",
		Image:          "img",
		Script:         "echo test",
		Owner:          types.DefaultOwner,
		IsolationLevel: types.IsolationLevelUser,
		BucketList:     []string{isolatedBucket},
		Input: []types.StorageIOConfig{{
			Provider:        "minio.default",
			Path:            "input/data",
			LifecyclePolicy: types.VolumeLifecycleRetain,
		}},
		StorageProviders: &types.StorageProviders{
			MinIO: map[string]*types.MinIOProvider{
				types.DefaultProvider: {
					Endpoint:  server.URL,
					Region:    "us-east-1",
					AccessKey: "ak",
					SecretKey: "sk",
				},
			},
		},
	}
	cfg := &types.Config{
		MinIOProvider: &types.MinIOProvider{
			Endpoint:  server.URL,
			Region:    "us-east-1",
			AccessKey: "ak",
			SecretKey: "sk",
		},
	}

	router := gin.New()
	client := testclient.NewSimpleClientset()
	router.PUT("/system/services", MakeUpdateHandler(cfg, client, back))
	body := `{
		"name":"svc",
		"image":"img",
		"script":"echo test",
		"isolation_level":"USER",
		"allowed_users":[]
	}`
	req := httptest.NewRequest(http.MethodPut, "/system/services", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Basic admin")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	if resp.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want %d: %s", resp.Code, http.StatusNoContent, resp.Body.String())
	}
	if !isolatedBucketDeleted.Load() {
		t.Fatal("expected removed user's isolated bucket to be deleted despite retain policy")
	}
}

func TestMakeUpdateHandlerVOTransitions(t *testing.T) {
	testsupport.SkipIfCannotListen(t)
	priv, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_, _ = fmt.Fprintf(w, `{"issuer":%q,"userinfo_endpoint":%q,"jwks_uri":%q}`, server.URL, server.URL+"/userinfo", server.URL+"/keys")
		case "/userinfo":
			_, _ = fmt.Fprint(w, `{"sub":"owner","group_membership":["vo1"]}`)
		case "/keys":
			_, _ = fmt.Fprint(w, buildRSAJWK(&priv.PublicKey))
		case "/minio/admin/v3/info":
			_, _ = fmt.Fprint(w, `{"Mode":"local","Region":"us-east-1"}`)
		default:
			_, _ = fmt.Fprint(w, `{"status":"success"}`)
		}
	}))
	defer server.Close()
	manager, err := auth.NewOIDCManager(server.URL, "owner", []string{"vo1", "vo2"})
	if err != nil {
		t.Fatal(err)
	}
	auth.ClusterOidcManagers[server.URL] = manager
	defer delete(auth.ClusterOidcManagers, server.URL)
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss": server.URL, "sub": "owner", "exp": time.Now().Add(time.Hour).Unix(),
	})
	rawToken, err := token.SignedString(priv)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, vo, authorization string
		status                  int
	}{
		{"configured but not member", "vo2", "Bearer " + rawToken, http.StatusBadRequest},
		{"invalid identity token", "vo1", "Bearer invalid", http.StatusBadRequest},
		{"unconfigured VO", "vo3", "Bearer " + rawToken, http.StatusBadRequest},
		{"authorized transition", "vo1", "Bearer " + rawToken, http.StatusNoContent},
		{"admin transition", "vo3", "Basic admin", http.StatusNoContent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := testclient.NewSimpleClientset(&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: auth.FormatUID("owner"), Namespace: auth.ServicesNamespace},
				Data:       map[string][]byte{"accessKey": []byte("owner"), "secretKey": []byte("test")},
			})
			back := backends.MakeFakeBackend()
			back.SetKubeClientset(client)
			back.Service = &types.Service{Name: "svc", Owner: "owner", VO: "old", Namespace: "owner-ns"}
			cfg := &types.Config{
				OIDCGroups: []string{"vo1", "vo2"},
				MinIOProvider: &types.MinIOProvider{
					Endpoint: server.URL, Region: "us-east-1", AccessKey: "ak", SecretKey: "sk",
				},
			}
			r := gin.New()
			r.Use(func(c *gin.Context) {
				c.Set("uidOrigin", "owner")
				c.Set("multitenancyConfig", auth.NewMultitenancyConfig(client, "owner"))
				c.Next()
			})
			r.PUT("/system/services", MakeUpdateHandler(cfg, client, back))
			body := fmt.Sprintf(`{"name":"svc","vo":%q,"image":"img","script":"echo","environment":{"secrets":{"PASSWORD":"value"}}}`, tc.vo)
			req := httptest.NewRequest(http.MethodPut, "/system/services", strings.NewReader(body))
			req.Header.Set("Authorization", tc.authorization)
			resp := httptest.NewRecorder()
			r.ServeHTTP(resp, req)
			if resp.Code != tc.status {
				t.Fatalf("expected %d, got %d: %s", tc.status, resp.Code, resp.Body.String())
			}
			if tc.status == http.StatusBadRequest {
				if back.UpdatedService != nil {
					t.Fatal("rejected VO transition updated backend")
				}
				for _, action := range client.Actions() {
					if action.GetResource().Resource == "secrets" && action.GetVerb() != "get" {
						t.Fatalf("rejected VO transition wrote secret: %s", action.GetVerb())
					}
				}
				return
			}
			if back.UpdatedService == nil || back.UpdatedService.VO != tc.vo {
				t.Fatalf("authorized VO transition did not reach backend: %+v", back.UpdatedService)
			}
			if tc.authorization != "Basic admin" && back.UpdatedService.Labels["vo"] != tc.vo {
				t.Fatalf("VO label not set: %+v", back.UpdatedService.Labels)
			}
			secretWritten := false
			for _, action := range client.Actions() {
				if action.GetResource().Resource == "secrets" && action.GetVerb() == "create" {
					secretWritten = true
				}
			}
			if !secretWritten {
				t.Fatal("authorized transition did not create service credentials/secrets")
			}
		})
	}
}

func TestMakeUpdateHandlerForbiddenOwner(t *testing.T) {
	gin.SetMode(gin.TestMode)
	back := backends.MakeFakeBackend()
	back.Service = &types.Service{Name: "svc", Owner: "owner"}
	cfg := &types.Config{MinIOProvider: &types.MinIOProvider{}}

	client := testclient.NewSimpleClientset()
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("uidOrigin", "other")
		c.Next()
	})
	r.PUT("/system/services", MakeUpdateHandler(cfg, client, back))

	body := `{"name":"svc","image":"img","script":"echo","token":"t","visibility":"private"}`
	req := httptest.NewRequest(http.MethodPut, "/system/services", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer token")
	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, req)

	if resp.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for different owner, got %d: %s", resp.Code, resp.Body.String())
	}
	if back.UpdatedService != nil {
		t.Fatalf("expected backend not to update service, got %+v", back.UpdatedService)
	}
}

func TestMakeUpdateHandlerRejectsVolumeMutation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	back := backends.MakeFakeBackend()
	back.Service = &types.Service{
		Name:  "svc",
		Owner: "owner",
		Volume: &types.ServiceVolumeConfig{
			Size:      "1Gi",
			MountPath: "/data",
		},
	}
	cfg := &types.Config{
		MinIOProvider: &types.MinIOProvider{},
	}

	r := gin.New()
	client := testclient.NewSimpleClientset()
	r.Use(func(c *gin.Context) {
		c.Set("uidOrigin", "owner")
		c.Next()
	})
	r.PUT("/system/services", MakeUpdateHandler(cfg, client, back))

	body := `{"name":"svc","image":"img","script":"echo","volume":{"size":"2Gi","mount_path":"/data"}}`
	req := httptest.NewRequest(http.MethodPut, "/system/services", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer token")
	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, req)

	if resp.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for volume mutation, got %d", resp.Code)
	}
}

func TestMakeUpdateHandlerLegacyServiceWithoutVolume(t *testing.T) {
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
			return
		}
		rw.WriteHeader(http.StatusOK)
		_, _ = rw.Write([]byte(`{"status": "success"}`))
	}))
	defer server.Close()

	back.Service = &types.Service{
		Name:  "svc",
		Token: "token",
		CPU:   "1.0",
		Owner: "owner@example.com",
		StorageProviders: &types.StorageProviders{
			MinIO: map[string]*types.MinIOProvider{types.DefaultProvider: {
				Region:    "us-east-1",
				Endpoint:  server.URL,
				AccessKey: "ak",
				SecretKey: "sk",
			}},
		},
	}

	cfg := &types.Config{
		MinIOProvider: &types.MinIOProvider{
			Endpoint:  server.URL,
			Region:    "us-east-1",
			AccessKey: "ak",
			SecretKey: "sk",
		},
	}

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("uidOrigin", "owner@example.com")
		c.Set("multitenancyConfig", auth.NewMultitenancyConfig(kubeClientset, "owner@example.com"))
		c.Next()
	})
	r.PUT("/system/services", MakeUpdateHandler(cfg, kubeClientset, back))

	body := `{"name":"svc","cluster_id":"oscar","memory":"1Gi","cpu":"1.0","log_level":"CRITICAL","image":"ghcr.io/grycap/cowsay","script":"echo hi","allowed_users":[]}`
	req := httptest.NewRequest(http.MethodPut, "/system/services", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer token")
	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, req)

	if resp.Code != http.StatusNoContent {
		t.Fatalf("expected 204 for legacy service update, got %d: %s", resp.Code, resp.Body.String())
	}
	if back.UpdatedService == nil {
		t.Fatal("expected backend to receive updated service")
	}
	if back.UpdatedService.Volume != nil {
		t.Fatalf("expected legacy service update to keep volume nil, got %+v", back.UpdatedService.Volume)
	}
}

func TestValidateServiceUpdateModelServingErrors(t *testing.T) {
	inferenceService := func() *types.Service {
		return &types.Service{
			Name:           "svc",
			CPU:            "0.2",
			Visibility:     types.PRIVATE,
			IsolationLevel: types.IsolationLevelService,
			ModelServing: &types.ModelServing{
				Spec: &types.KserveInference{
					ModelFormat: "onnx",
					Source:      "s3://model",
					APIVersion:  "v1",
				},
			},
		}
	}

	t.Run("rejects ModelServing type change", func(t *testing.T) {
		oldService := inferenceService()
		newService := inferenceService()
		newService.ModelServing = &types.ModelServing{
			Spec: &types.KserveLLMInference{Source: "hf://model"},
		}

		err := validateServiceUpdate(oldService, newService, &types.Config{
			KserveEnable:             true,
			ExposedServicesRouteKind: types.HTTPROUTE,
		})
		if err == nil || !strings.Contains(err.Error(), `cannot change ModelServing service type from "inference" to "llm_inference"`) {
			t.Fatalf("expected ModelServing type change error, got %v", err)
		}
	})

	t.Run("rejects unsupported Model Serving", func(t *testing.T) {
		oldService := inferenceService()
		newService := inferenceService()

		err := validateServiceUpdate(oldService, newService, &types.Config{
			KserveEnable:             false,
			ExposedServicesRouteKind: types.HTTPROUTE,
		})
		if err == nil || !strings.Contains(err.Error(), "model serving is not supported in this OSCAR deployment") {
			t.Fatalf("expected unsupported Model Serving error, got %v", err)
		}
	})
}

func TestMakeUpdateHandlerValidatesModelServingUpdates(t *testing.T) {
	tests := []struct {
		name        string
		oldService  *types.Service
		cfg         *types.Config
		body        string
		wantErrText string
	}{
		{
			name: "ModelServing type change",
			oldService: &types.Service{
				Name:   "svc",
				Script: "echo 'Hello, World!'",
				ModelServing: &types.ModelServing{
					Spec: &types.KserveInference{
						ModelFormat: "onnx",
						Source:      "s3://model",
						APIVersion:  "v1",
						SetAuth:     true,
					},
				},
			},
			cfg: &types.Config{
				KserveEnable:             true,
				ExposedServicesRouteKind: types.HTTPROUTE,
				MinIOProvider:            &types.MinIOProvider{},
			},
			body:        `{"name":"svc","script":"echo","model_serving":{"llm_inference":{"source":"hf://model"}}}`,
			wantErrText: `cannot change ModelServing service type from "inference" to "llm_inference"`,
		},
		{
			name: "unsupported Model Serving",
			oldService: &types.Service{
				Name:   "svc",
				Script: "echo 'Hello, World!'",
				ModelServing: &types.ModelServing{
					Spec: &types.KserveInference{
						ModelFormat: "onnx",
						Source:      "s3://model",
						APIVersion:  "v1",
						SetAuth:     true,
					},
				},
			},
			cfg: &types.Config{
				ExposedServicesRouteKind: types.HTTPROUTE,
				MinIOProvider:            &types.MinIOProvider{},
			},
			body:        `{"name":"svc","script":"echo","model_serving":{"inference":{"model_format":"onnx","source":"s3://model","api_version":"v1"}}}`,
			wantErrText: "model serving is not supported in this OSCAR deployment",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			back := backends.MakeFakeBackend()
			back.Service = tt.oldService
			client := testclient.NewSimpleClientset()
			router := gin.New()
			router.PUT("/system/services", MakeUpdateHandler(tt.cfg, client, back))

			req := httptest.NewRequest(http.MethodPut, "/system/services", strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "******")
			resp := httptest.NewRecorder()
			router.ServeHTTP(resp, req)

			if resp.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d; body: %s", resp.Code, http.StatusBadRequest, resp.Body.String())
			}
			if !strings.Contains(resp.Body.String(), tt.wantErrText) {
				t.Fatalf("response body = %q, want it to contain %q", resp.Body.String(), tt.wantErrText)
			}
			if back.UpdatedService != nil {
				t.Fatalf("expected validation to prevent backend update, got %+v", back.UpdatedService)
			}
		})
	}
}

func testScriptlessServices(t *testing.T, router http.Handler, cfg *types.Config, method string) {
	success := http.StatusCreated
	if method == http.MethodPut {
		success = http.StatusNoContent
	}
	for _, tc := range []struct {
		name, backend, fields string
		status                int
	}{
		{"native", "knative", `"synchronous":{"mode":"http"}`, success},
		{"default", "knative", `"synchronous":{}`, 400},
		{"script", "knative", `"synchronous":{"mode":"script"}`, 400},
		{"other backend", "openfaas", `"synchronous":{"mode":"http"}`, 400},
		{"unknown mode", "knative", `"script":"echo","synchronous":{"mode":"unknown"}`, 400},
		{"interlink", "knative", `"synchronous":{"mode":"http"},"interlink_node_name":"virtual"`, 400},
		{"expose", "knative", `"synchronous":{"mode":"http"},"expose":{"api_port":[8080]}`, 400},
		{"model serving", "knative", `"synchronous":{"mode":"http"},"model_serving":{}`, 400},
		{"async input", "knative", `"synchronous":{"mode":"http"},"input":[{"storage_provider":"minio.default","path":"bucket/input"}]`, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg.ServerlessBackend = tc.backend
			req := httptest.NewRequest(method, "/system/services", strings.NewReader(`{"name":"cowsay","image":"anydoc",`+tc.fields+"}"))
			req.Header.Set("Authorization", "Bearer token")
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			if w.Code != tc.status {
				t.Fatalf("status %d, want %d: %s", w.Code, tc.status, w.Body.String())
			}
		})
	}
}
