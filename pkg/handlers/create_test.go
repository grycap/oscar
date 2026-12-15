/*
Copyright (C) GRyCAP - I3M - UPV

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package handlers

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
	"testing"
	"time"

	"net/http"
	"net/http/httptest"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v4"
	"github.com/grycap/oscar/v4/pkg/backends"
	"github.com/grycap/oscar/v4/pkg/testsupport"
	"github.com/grycap/oscar/v4/pkg/types"
	"github.com/grycap/oscar/v4/pkg/utils"
	"github.com/grycap/oscar/v4/pkg/utils/auth"
	corev1 "k8s.io/api/core/v1"
	k8serr "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	testclient "k8s.io/client-go/kubernetes/fake"
)

type createMinIORecorder struct {
	mu    sync.Mutex
	calls []string
}

func (r *createMinIORecorder) add(call string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, call)
}

func (r *createMinIORecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

func TestMakeCreateHandler(t *testing.T) {
	testsupport.SkipIfCannotListen(t)

	baseNamespace := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "oscar-svc",
		},
	}

	storageClass := "nfs"
	basePV := &corev1.PersistentVolume{
		ObjectMeta: metav1.ObjectMeta{
			Name: "oscar-runtime-pv",
		},
		Spec: corev1.PersistentVolumeSpec{
			Capacity: corev1.ResourceList{
				corev1.ResourceStorage: resource.MustParse("2Gi"),
			},
			AccessModes:                   []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany},
			PersistentVolumeReclaimPolicy: corev1.PersistentVolumeReclaimRetain,
			StorageClassName:              "nfs",
			PersistentVolumeSource: corev1.PersistentVolumeSource{
				NFS: &corev1.NFSVolumeSource{
					Server: "nfs.example.com",
					Path:   "/exports/oscar",
				},
			},
		},
	}
	basePV.Spec.ClaimRef = &corev1.ObjectReference{
		Kind:      "PersistentVolumeClaim",
		Namespace: "oscar-svc",
		Name:      types.PVCName,
	}

	basePVC := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      types.PVCName,
			Namespace: "oscar-svc",
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceStorage: resource.MustParse("2Gi"),
				},
			},
			VolumeName:       basePV.Name,
			StorageClassName: &storageClass,
		},
		Status: corev1.PersistentVolumeClaimStatus{
			Phase: corev1.ClaimBound,
		},
	}

	back := backends.MakeFakeBackend()
	baseSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      auth.FormatUID("somelonguid@egi.eu"),
			Namespace: "oscar-svc",
		},
		Data: map[string][]byte{
			auth.OIDCUID:   []byte("somelonguid@egi.eu"),
			auth.AccessKey: []byte("somelonguid@egi.eu"),
			auth.SecretKey: []byte("secret"),
		},
		Type: corev1.SecretTypeOpaque,
	}

	kubeClientset := testclient.NewSimpleClientset(baseNamespace, basePV, basePVC, baseSecret)
	back.SetKubeClientset(kubeClientset)

	// Create a fake MinIO server
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, hreq *http.Request) {
		fmt.Printf("Received request: %s %s\n", hreq.Method, hreq.URL.String())
		if hreq.URL.Path != "/test" && hreq.URL.Path != "/" && hreq.URL.Path != "/test/" && hreq.URL.Path != "/test/input/" && hreq.URL.Path != "/test/output/" && hreq.URL.Path != "/test/mount/" && !strings.HasPrefix(hreq.URL.Path, "/minio/admin/v3/") && !strings.HasPrefix(hreq.URL.Path, "/test-somelongui") {
			t.Errorf("Unexpected path in request, got: %s", hreq.URL.Path)
		}

		if hreq.URL.Path == "/minio/admin/v3/info" {
			rw.WriteHeader(http.StatusOK)
			_, _ = rw.Write([]byte(`{"Mode": "local", "Region": "us-east-1"}`))
		} else if strings.HasPrefix(hreq.URL.Path, "/minio/admin/v3/info-canned-policy") {
			rw.WriteHeader(http.StatusOK)
			_, _ = rw.Write([]byte(`{
				"Version": "2012-10-17",
				"Statement": [
					{
						"Effect": "Allow",
						"Action": [
							"s3:*"
						],
						"Resource": [
							"arn:aws:s3:::test/*",
						]
					}
				]
			}`))
		} else if strings.HasPrefix(hreq.URL.Path, "/minio/admin/v3/set-user-or-group-policy") {
			rw.WriteHeader(http.StatusOK)
			_, _ = rw.Write([]byte(`{"status":"success","binding":"done"}`))
		} else if hreq.Method == http.MethodGet && strings.HasPrefix(hreq.URL.Path, "/test") && hreq.URL.RawQuery == "location=" {
			rw.WriteHeader(http.StatusOK)
			_, _ = rw.Write([]byte(`<LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/"/>`))
		} else {
			rw.WriteHeader(http.StatusOK)
			_, _ = rw.Write([]byte(`{"status": "success"}`))
		}
	}))

	// and set the MinIO endpoint to the fake server
	cfg := types.Config{
		MinIOProvider: &types.MinIOProvider{
			Endpoint:  server.URL,
			Region:    "us-east-1",
			AccessKey: "minioadmin",
			SecretKey: "minioadmin",
			Verify:    false,
		},
		ServicesNamespace: "oscar-svc",
		Namespace:         "oscar",
	}

	r := gin.Default()
	r.Use(func(c *gin.Context) {
		c.Set("uidOrigin", "somelonguid@egi.eu")
		c.Set("multitenancyConfig", auth.NewMultitenancyConfig(kubeClientset, "somelonguid@egi.eu"))
		c.Next()
	})
	r.POST("/system/services", MakeCreateHandler(&cfg, kubeClientset, back))

	scenarios := []struct {
		name           string
		visibility     string
		allowedUsers   []string
		expectedStatus int
		namespace      string
		authHeader     string
	}{
		{name: "PublicVisibility", visibility: "public", expectedStatus: http.StatusCreated},
		{name: "InvalidVisibility", visibility: "private", expectedStatus: http.StatusCreated},
		{name: "EmptyVisibility", expectedStatus: http.StatusCreated}, // Assuming default is allowed
		{name: "AdminCustomNamespace", visibility: "private", expectedStatus: http.StatusCreated, namespace: "custom-admin-ns", authHeader: "Basic admin"},
	}

	for _, s := range scenarios {
		t.Run(s.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			namespaceJSON := ""
			if s.namespace != "" {
				namespaceJSON = `,"namespace":"` + s.namespace + `"`
			}

			body := strings.NewReader(`
				{
					"name": "cowsay",
					"cluster_id": "oscar",
					"memory": "1Gi",
					"cpu": "1.0",
					"log_level": "CRITICAL",
					"image": "ghcr.io/grycap/cowsay",
					"script": "test",
					"input": [
					],
					"output": [
					],
					"mount": {
						"storage_provider": "minio",
						"path": "test/mount"
					},
					"storage_providers": {
						"webdav": {
							"id": {
								"hostname": "` + server.URL + `",
								"login": "user",
								"password": "pass"
							}
						}
					},
					"isolation_level": "",
					"bucket_list": [],
					"visibility": "` + s.visibility + `",
					"allowed_users": []` + namespaceJSON + `
				}`)

			req, _ := http.NewRequest("POST", "/system/services", body)
			if s.authHeader == "" {
				req.Header.Add("Authorization", "Bearer token")
			} else {
				req.Header.Add("Authorization", s.authHeader)
			}
			r.ServeHTTP(w, req)

			if w.Code != s.expectedStatus {
				fmt.Println("response: ", w.Body)
				t.Errorf("expecting code %d, got %d", s.expectedStatus, w.Code)
			}
			if w.Code == http.StatusCreated {
				expectedNamespace := utils.BuildUserNamespace(&cfg, "somelonguid@egi.eu")
				if s.namespace != "" {
					expectedNamespace = s.namespace
				}
				if back.CreatedService == nil || back.CreatedService.Namespace != expectedNamespace {
					t.Fatalf("expected service in namespace %q, got %+v", expectedNamespace, back.CreatedService)
				}
			}
		})
	}

	testScriptlessServices(t, r, &cfg, http.MethodPost)

	// Close the fake MinIO server
	defer server.Close()
}

func TestMakeCreateHandlerRejectsClientNamespace(t *testing.T) {
	for _, namespace := range []string{"other-tenant", "oscar-svc"} {
		t.Run(namespace, func(t *testing.T) {
			kubeClientset := testclient.NewSimpleClientset()
			back := backends.MakeFakeBackend()
			back.SetKubeClientset(kubeClientset)
			cfg := &types.Config{ServicesNamespace: "oscar-svc", MinIOProvider: &types.MinIOProvider{Endpoint: "http://127.0.0.1:1"}}
			r := gin.New()
			r.Use(func(c *gin.Context) {
				c.Set("uidOrigin", "owner@example.com")
				c.Set("multitenancyConfig", auth.NewMultitenancyConfig(kubeClientset, "owner@example.com"))
				c.Next()
			})
			r.POST("/system/services", MakeCreateHandler(cfg, kubeClientset, back))

			body := fmt.Sprintf(`{"name":"svc","image":"img","script":"echo test","namespace":%q,"environment":{"secrets":{"key":"value"}}}`, namespace)
			req := httptest.NewRequest(http.MethodPost, "/system/services", strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer token")
			resp := httptest.NewRecorder()
			r.ServeHTTP(resp, req)

			if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), "namespace") {
				t.Fatalf("expected namespace rejection (400), got %d: %s", resp.Code, resp.Body.String())
			}
			if back.CreatedService != nil || len(kubeClientset.Actions()) != 0 {
				t.Fatalf("rejected request wrote resources: service=%v, actions=%v", back.CreatedService, kubeClientset.Actions())
			}
		})
	}
}

func TestMakeCreateHandlerWebhookError(t *testing.T) {
	testsupport.SkipIfCannotListen(t)
	back := backends.MakeFakeBackend()
	kubeClientset := testclient.NewSimpleClientset()

	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, hreq *http.Request) {
		// Simulate MinIO info ok, but webhook restart error
		if hreq.URL.Path == "/minio/admin/v3/info" {
			rw.WriteHeader(http.StatusOK)
			_, _ = rw.Write([]byte(`{"Mode": "local", "Region": "us-east-1"}`))
			return
		}
		if strings.HasPrefix(hreq.URL.Path, "/minio/admin/v3/service") {
			rw.WriteHeader(http.StatusInternalServerError)
			return
		}
		rw.WriteHeader(http.StatusOK)
		_, _ = rw.Write([]byte(`{"Status": "success"}`))
	}))
	defer server.Close()

	cfg := types.Config{
		MinIOProvider: &types.MinIOProvider{
			Endpoint:  server.URL,
			Region:    "us-east-1",
			AccessKey: "ak",
			SecretKey: "sk",
			Verify:    false,
		},
	}

	r := gin.Default()
	r.Use(func(c *gin.Context) {
		c.Set("uidOrigin", "owner@example.com")
		c.Set("multitenancyConfig", auth.NewMultitenancyConfig(kubeClientset, "owner@example.com"))
		c.Next()
	})
	r.POST("/system/services", MakeCreateHandler(&cfg, kubeClientset, back))

	body := strings.NewReader(`{"name":"svc","image":"img","script":"echo","mount":{"storage_provider":"minio","path":"test/mount"},"visibility":"public"}`)
	req := httptest.NewRequest(http.MethodPost, "/system/services", body)
	req.Header.Set("Authorization", "Bearer token")
	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, req)

	if resp.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 on webhook failure, got %d", resp.Code)
	}
}

func TestMakeCreateHandlerVolumeFlows(t *testing.T) {
	testsupport.SkipIfCannotListen(t)

	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, hreq *http.Request) {
		if hreq.URL.Path != "/test" && hreq.URL.Path != "/" && hreq.URL.Path != "/test/" && hreq.URL.Path != "/test/input/" && hreq.URL.Path != "/test/output/" && hreq.URL.Path != "/test/mount/" && !strings.HasPrefix(hreq.URL.Path, "/minio/admin/v3/") {
			t.Errorf("Unexpected path in request, got: %s", hreq.URL.Path)
		}
		if hreq.URL.Path == "/minio/admin/v3/info" {
			rw.WriteHeader(http.StatusOK)
			_, _ = rw.Write([]byte(`{"Mode": "local", "Region": "us-east-1"}`))
			return
		}
		if strings.HasPrefix(hreq.URL.Path, "/minio/admin/v3/info-canned-policy") {
			rw.WriteHeader(http.StatusOK)
			_, _ = rw.Write([]byte(`{
				"Version": "2012-10-17",
				"Statement": [
					{
						"Effect": "Allow",
						"Action": [
							"s3:*"
						],
						"Resource": [
							"arn:aws:s3:::test/*"
						]
					}
				]
			}`))
			return
		}
		if strings.HasPrefix(hreq.URL.Path, "/minio/admin/v3/set-user-or-group-policy") {
			rw.WriteHeader(http.StatusOK)
			_, _ = rw.Write([]byte(`{"status":"success","binding":"done"}`))
			return
		}
		if hreq.Method == http.MethodGet && strings.HasPrefix(hreq.URL.Path, "/test") && hreq.URL.RawQuery == "location=" {
			rw.WriteHeader(http.StatusOK)
			_, _ = rw.Write([]byte(`<LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/"/>`))
			return
		}
		rw.WriteHeader(http.StatusOK)
		_, _ = rw.Write([]byte(`{"status":"success"}`))
	}))
	defer server.Close()

	cfg := &types.Config{
		MinIOProvider: &types.MinIOProvider{
			Endpoint:  server.URL,
			Region:    "us-east-1",
			AccessKey: "ak",
			SecretKey: "sk",
			Verify:    false,
		},
		ServicesNamespace: "oscar-svc",
	}

	makeRouter := func(back *backends.FakeBackend, kubeClientset *testclient.Clientset) *gin.Engine {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set("uidOrigin", "owner@example.com")
			c.Set("multitenancyConfig", auth.NewMultitenancyConfig(kubeClientset, "owner@example.com"))
			c.Next()
		})
		r.POST("/system/services", MakeCreateHandler(cfg, kubeClientset, back))
		return r
	}

	t.Run("create new volume defaults name and lifecycle", func(t *testing.T) {
		baseNamespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "oscar-svc"}}
		basePV := &corev1.PersistentVolume{
			ObjectMeta: metav1.ObjectMeta{Name: "oscar-runtime-pv"},
			Spec: corev1.PersistentVolumeSpec{
				PersistentVolumeSource: corev1.PersistentVolumeSource{
					NFS: &corev1.NFSVolumeSource{Server: "nfs.example.com", Path: "/exports/oscar"},
				},
			},
		}
		basePVC := &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: types.PVCName, Namespace: "oscar-svc"},
			Spec:       corev1.PersistentVolumeClaimSpec{VolumeName: basePV.Name},
			Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		baseSecret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: auth.FormatUID("owner@example.com"), Namespace: "oscar-svc"},
			Data: map[string][]byte{
				auth.OIDCUID:   []byte("owner@example.com"),
				auth.AccessKey: []byte("owner@example.com"),
				auth.SecretKey: []byte("secret"),
			},
		}
		kubeClientset := testclient.NewSimpleClientset(baseNamespace, basePV, basePVC, baseSecret)
		back := backends.MakeFakeBackend()
		back.SetKubeClientset(kubeClientset)

		req := httptest.NewRequest(http.MethodPost, "/system/services", strings.NewReader(`{"name":"svc","image":"img","script":"echo","volume":{"size":"1Gi","mount_path":"/data"},"visibility":"public"}`))
		req.Header.Set("Authorization", "Bearer token")
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		makeRouter(back, kubeClientset).ServeHTTP(resp, req)

		if resp.Code != http.StatusCreated {
			t.Fatalf("expected 201, got %d: %s", resp.Code, resp.Body.String())
		}
		if back.CreatedService == nil || back.CreatedService.Volume == nil {
			t.Fatalf("expected created service with volume")
		}
		if back.CreatedService.Volume.Name != "svc" {
			t.Fatalf("expected derived volume name svc, got %q", back.CreatedService.Volume.Name)
		}
		if back.CreatedService.Volume.LifecyclePolicy != types.VolumeLifecycleDelete {
			t.Fatalf("expected default lifecycle delete, got %q", back.CreatedService.Volume.LifecyclePolicy)
		}
	})

	t.Run("mount existing volume by name", func(t *testing.T) {
		baseNamespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "oscar-svc"}}
		basePV := &corev1.PersistentVolume{
			ObjectMeta: metav1.ObjectMeta{Name: "oscar-runtime-pv"},
			Spec: corev1.PersistentVolumeSpec{
				PersistentVolumeSource: corev1.PersistentVolumeSource{
					NFS: &corev1.NFSVolumeSource{Server: "nfs.example.com", Path: "/exports/oscar"},
				},
			},
		}
		basePVC := &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: types.PVCName, Namespace: "oscar-svc"},
			Spec:       corev1.PersistentVolumeClaimSpec{VolumeName: basePV.Name},
			Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		}
		baseSecret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: auth.FormatUID("owner@example.com"), Namespace: "oscar-svc"},
			Data: map[string][]byte{
				auth.OIDCUID:   []byte("owner@example.com"),
				auth.AccessKey: []byte("owner@example.com"),
				auth.SecretKey: []byte("secret"),
			},
		}
		kubeClientset := testclient.NewSimpleClientset(baseNamespace, basePV, basePVC, baseSecret)
		back := backends.MakeFakeBackend()
		back.SetKubeClientset(kubeClientset)
		namespace, err := utils.EnsureUserNamespace(t.Context(), kubeClientset, cfg, "owner@example.com")
		if err != nil {
			t.Fatalf("unexpected namespace error: %v", err)
		}
		_, _ = kubeClientset.CoreV1().PersistentVolumeClaims(namespace).Create(t.Context(), &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "shared-data",
				Namespace: namespace,
				Labels: map[string]string{
					types.ManagedVolumeLabel:     "true",
					types.ManagedVolumeNameLabel: "shared-data",
				},
			},
		}, metav1.CreateOptions{})

		req := httptest.NewRequest(http.MethodPost, "/system/services", strings.NewReader(`{"name":"svc","image":"img","script":"echo","volume":{"name":"shared-data","mount_path":"/data"},"visibility":"public"}`))
		req.Header.Set("Authorization", "Bearer token")
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		makeRouter(back, kubeClientset).ServeHTTP(resp, req)

		if resp.Code != http.StatusCreated {
			t.Fatalf("expected 201, got %d: %s", resp.Code, resp.Body.String())
		}
		if back.CreatedService == nil || back.CreatedService.Volume == nil {
			t.Fatalf("expected created service with volume")
		}
		if back.CreatedService.Volume.Name != "shared-data" || back.CreatedService.Volume.Size != "" {
			t.Fatalf("expected mount-existing volume, got %+v", *back.CreatedService.Volume)
		}
	})
}

func TestMakeCreateHandlerEnforcesMinIOQuotaForServiceBuckets(t *testing.T) {
	testsupport.SkipIfCannotListen(t)
	gin.SetMode(gin.TestMode)

	user := "owner@example.com"
	recorder := &createMinIORecorder{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorder.add(r.Method + " " + r.URL.RequestURI())
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/":
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<ListAllMyBucketsResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Buckets><Bucket><Name>existing</Name></Bucket></Buckets></ListAllMyBucketsResult>`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.RawQuery, "tagging"):
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<Tagging><TagSet><Tag><Key>owner</Key><Value>` + user + `</Value></Tag></TagSet></Tagging>`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.RawQuery, "location"):
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/">us-east-1</LocationConstraint>`))
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"Status":"success"}`))
		}
	}))
	defer server.Close()

	cfg, back, kubeClientset := newServiceQuotaTestContext(t, user, server.URL, map[string]string{"buckets": "1"})
	router := newServiceQuotaTestRouter(cfg, back, kubeClientset, user)

	req := httptest.NewRequest(http.MethodPost, "/system/services", strings.NewReader(`{"name":"svc","image":"img","script":"echo","mount":{"storage_provider":"minio","path":"new-bucket/mount"},"visibility":"public"}`))
	req.Header.Set("Authorization", "Bearer token")
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	if resp.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d: %s", resp.Code, resp.Body.String())
	}
	var quotaResp struct {
		Status  string         `json:"status"`
		Code    string         `json:"code"`
		Error   string         `json:"error"`
		Details map[string]any `json:"details"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &quotaResp); err != nil {
		t.Fatalf("expected machine-readable JSON quota response, got %q: %v", resp.Body.String(), err)
	}
	if quotaResp.Status != "error" || quotaResp.Code != "QuotaExceeded" {
		t.Fatalf("unexpected quota rejection body: status=%q code=%q", quotaResp.Status, quotaResp.Code)
	}
	if quotaResp.Error == "" {
		t.Errorf("expected non-empty error message in quota rejection body")
	}
	if got, ok := quotaResp.Details["limit"].(float64); !ok || got != 1 {
		t.Errorf("expected quota limit 1 in details, got %v", quotaResp.Details["limit"])
	}
	if back.CreatedService != nil {
		t.Fatalf("service was created despite bucket quota rejection")
	}
	for _, call := range recorder.snapshot() {
		if strings.HasPrefix(call, "PUT /new-bucket") {
			t.Fatalf("bucket was created despite bucket quota rejection: %v", recorder.snapshot())
		}
	}
}

func TestMakeCreateHandlerAppliesStoragePerBucketQuotaForServiceBuckets(t *testing.T) {
	testsupport.SkipIfCannotListen(t)
	gin.SetMode(gin.TestMode)

	user := "owner@example.com"
	recorder := &createMinIORecorder{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorder.add(r.Method + " " + r.URL.RequestURI())
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/":
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<ListAllMyBucketsResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Buckets></Buckets></ListAllMyBucketsResult>`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.RawQuery, "location"):
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/">us-east-1</LocationConstraint>`))
		case strings.HasPrefix(r.URL.Path, "/minio/admin/v3/info-canned-policy"):
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"Status":"success"}`))
		}
	}))
	defer server.Close()

	cfg, back, kubeClientset := newServiceQuotaTestContext(t, user, server.URL, map[string]string{"buckets": "2", "storage_per_bucket": "100Gi"})
	router := newServiceQuotaTestRouter(cfg, back, kubeClientset, user)

	req := httptest.NewRequest(http.MethodPost, "/system/services", strings.NewReader(`{"name":"svc","image":"img","script":"echo","mount":{"storage_provider":"minio","path":"new-bucket/mount"},"visibility":"public"}`))
	req.Header.Set("Authorization", "Bearer token")
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	if resp.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", resp.Code, resp.Body.String())
	}
	var sawQuota bool
	for _, call := range recorder.snapshot() {
		if strings.Contains(call, "set-bucket-quota") {
			sawQuota = true
			break
		}
	}
	if !sawQuota {
		t.Fatalf("expected set-bucket-quota admin call, got %v", recorder.snapshot())
	}
}

func TestMakeCreateHandlerPreservesServiceBucketsWithoutMinIOQuota(t *testing.T) {
	testsupport.SkipIfCannotListen(t)
	gin.SetMode(gin.TestMode)

	user := "owner@example.com"
	recorder := &createMinIORecorder{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorder.add(r.Method + " " + r.URL.RequestURI())
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/":
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<ListAllMyBucketsResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Buckets></Buckets></ListAllMyBucketsResult>`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.RawQuery, "location"):
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/">us-east-1</LocationConstraint>`))
		case strings.HasPrefix(r.URL.Path, "/minio/admin/v3/info-canned-policy"):
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"Status":"success"}`))
		}
	}))
	defer server.Close()

	cfg, back, kubeClientset := newServiceQuotaTestContext(t, user, server.URL, nil)
	router := newServiceQuotaTestRouter(cfg, back, kubeClientset, user)

	req := httptest.NewRequest(http.MethodPost, "/system/services", strings.NewReader(`{"name":"svc","image":"img","script":"echo","mount":{"storage_provider":"minio","path":"new-bucket/mount"},"visibility":"public"}`))
	req.Header.Set("Authorization", "Bearer token")
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	if resp.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", resp.Code, resp.Body.String())
	}
	for _, call := range recorder.snapshot() {
		if strings.Contains(call, "set-bucket-quota") {
			t.Fatalf("unexpected set-bucket-quota admin call without quota config: %v", recorder.snapshot())
		}
	}
}

func TestCollectMinIOBucketCandidatesIgnoresIsolationBuckets(t *testing.T) {
	service := &types.Service{
		Input: []types.StorageIOConfig{
			{Provider: "minio.default", Path: "service-bucket/input"},
		},
		BucketList: []string{
			"service-bucket-user-a",
			"service-bucket-user-b",
		},
	}

	candidates := collectMinIOBucketCandidates(service)
	if len(candidates) != 1 || candidates[0] != "service-bucket" {
		t.Fatalf("expected only the declared service bucket, got %v", candidates)
	}
}

func TestCheckValuesLegacyStorageFlowsPreserveNilVolume(t *testing.T) {
	cfg := &types.Config{
		MinIOProvider: &types.MinIOProvider{
			Endpoint:  "http://minio:9000",
			Region:    "us-east-1",
			AccessKey: "ak",
			SecretKey: "sk",
			Verify:    false,
		},
	}

	service := types.Service{
		Name:   "legacy-svc",
		Image:  "img",
		Script: "echo",
		Mount: types.StorageIOConfig{
			Provider: "minio.default",
			Path:     "test/mount",
		},
		Input: []types.StorageIOConfig{
			{Provider: "minio.default", Path: "test/input"},
		},
		Output: []types.StorageIOConfig{
			{Provider: "minio.default", Path: "test/output"},
		},
	}

	checkValues(&service, cfg)

	if service.Volume != nil {
		t.Fatalf("expected legacy storage flow to keep volume nil, got %+v", service.Volume)
	}
	if service.Mount.Path != "test/mount" || service.Mount.Provider != "minio.default" {
		t.Fatalf("expected mount configuration to be preserved, got %+v", service.Mount)
	}
	if len(service.Input) != 1 || service.Input[0].Path != "test/input" {
		t.Fatalf("expected input configuration to be preserved, got %+v", service.Input)
	}
	if len(service.Output) != 1 || service.Output[0].Path != "test/output" {
		t.Fatalf("expected output configuration to be preserved, got %+v", service.Output)
	}
}

func newServiceQuotaTestContext(t *testing.T, user, minIOEndpoint string, quotaData map[string]string) (*types.Config, *backends.FakeBackend, *testclient.Clientset) {
	t.Helper()
	cfg := &types.Config{
		Namespace:         "oscar",
		ServicesNamespace: "oscar-svc",
		MinIOQuotaEnabled: true,
		MinIOProvider: &types.MinIOProvider{
			Endpoint:  minIOEndpoint,
			Region:    "us-east-1",
			AccessKey: "minioadmin",
			SecretKey: "minioadmin",
			Verify:    false,
		},
	}
	userNamespace := utils.BuildUserNamespace(cfg, user)
	storageClass := "nfs"
	basePV := &corev1.PersistentVolume{
		ObjectMeta: metav1.ObjectMeta{Name: "oscar-runtime-pv"},
		Spec: corev1.PersistentVolumeSpec{
			Capacity: corev1.ResourceList{
				corev1.ResourceStorage: resource.MustParse("2Gi"),
			},
			AccessModes:                   []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany},
			PersistentVolumeReclaimPolicy: corev1.PersistentVolumeReclaimRetain,
			StorageClassName:              storageClass,
			PersistentVolumeSource: corev1.PersistentVolumeSource{
				NFS: &corev1.NFSVolumeSource{Server: "nfs.example.com", Path: "/exports/oscar"},
			},
		},
	}
	basePV.Spec.ClaimRef = &corev1.ObjectReference{
		Kind:      "PersistentVolumeClaim",
		Namespace: cfg.ServicesNamespace,
		Name:      types.PVCName,
	}
	basePVC := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: types.PVCName, Namespace: cfg.ServicesNamespace},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("2Gi")},
			},
			VolumeName:       basePV.Name,
			StorageClassName: &storageClass,
		},
		Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
	}
	objects := []runtime.Object{
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: cfg.ServicesNamespace}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: userNamespace}},
		basePV,
		basePVC,
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: auth.FormatUID(user), Namespace: cfg.ServicesNamespace},
			Data: map[string][]byte{
				auth.OIDCUID:   []byte(user),
				auth.AccessKey: []byte(user),
				auth.SecretKey: []byte("secret"),
			},
		},
	}
	if quotaData != nil {
		objects = append(objects, &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: utils.GetDefaultMinIOQuotaConfigMapName(), Namespace: userNamespace},
			Data:       quotaData,
		})
	}
	kubeClientset := testclient.NewSimpleClientset(objects...)
	back := backends.MakeFakeBackend()
	back.SetKubeClientset(kubeClientset)
	return cfg, back, kubeClientset
}

func newServiceQuotaTestRouter(cfg *types.Config, back *backends.FakeBackend, kubeClientset *testclient.Clientset, user string) *gin.Engine {
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("uidOrigin", user)
		c.Set("userName", "Alice")
		c.Set("multitenancyConfig", auth.NewMultitenancyConfig(kubeClientset, user))
		c.Next()
	})
	router.POST("/system/services", MakeCreateHandler(cfg, kubeClientset, back))
	return router
}

func TestCheckValuesDefaults(t *testing.T) {
	cfg := types.Config{
		MinIOProvider: &types.MinIOProvider{
			Endpoint: "http://minio:9000",
			Region:   "us-east-1",
			Verify:   false,
		},
	}

	service := types.Service{
		Name:        "demo",
		LogLevel:    "invalid",
		Labels:      nil,
		Annotations: map[string]string{},
	}

	checkValues(&service, &cfg)

	if service.Memory != defaultMemory {
		t.Fatalf("expected default memory %s, got %s", defaultMemory, service.Memory)
	}
	if service.CPU != defaultCPU {
		t.Fatalf("expected default cpu %s, got %s", defaultCPU, service.CPU)
	}
	if service.Visibility != types.PRIVATE {
		t.Fatalf("expected visibility %s, got %s", types.PRIVATE, service.Visibility)
	}
	if service.LogLevel != defaultLogLevel {
		t.Fatalf("expected log level %s, got %s", defaultLogLevel, service.LogLevel)
	}
	if service.Labels[types.ServiceLabel] != service.Name {
		t.Fatalf("expected service label to be set for %s", service.Name)
	}
	if service.StorageProviders == nil || service.StorageProviders.MinIO == nil {
		t.Fatalf("expected default MinIO provider to be created")
	}
	if service.StorageProviders.MinIO[types.DefaultProvider].AccessKey != "hidden" {
		t.Fatalf("expected hidden credentials to be used")
	}
	if service.Token == "" {
		t.Fatalf("expected token to be generated")
	}
}

func TestGetProviderInfo(t *testing.T) {
	provID, provName := getProviderInfo("minio.custom")
	if provName != types.MinIOName || provID != "custom" {
		t.Fatalf("unexpected provider info: %s %s", provName, provID)
	}

	provID, provName = getProviderInfo("rucio")
	if provName != types.RucioName || provID != types.DefaultProvider {
		t.Fatalf("expected default provider id, got %s %s", provName, provID)
	}
}

func TestValidateServiceCreation(t *testing.T) {
	cfg := &types.Config{
		KserveEnable:             false,
		ExposedServicesRouteKind: types.HTTPROUTE,
	}

	tests := []struct {
		name            string
		service         types.Service
		cfg             *types.Config
		wantErr         bool
		wantErrContains string
		wantKserveTag   bool
	}{
		{
			name: "documented notebook mount options",
			service: types.Service{
				Name: "notebook", Image: "img", CPU: "0.2", Script: "echo test",
				Visibility: types.PUBLIC, IsolationLevel: types.IsolationLevelService,
				Mount: types.StorageIOConfig{Provider: "minio.default", Path: "/notebook", Options: "--buffer-size 128M --vfs-read-chunk-size 64M"},
			},
			cfg: cfg,
		},
		{
			name: "valid non-kserve service",
			service: types.Service{
				Name:           "svc",
				Image:          "img",
				CPU:            "0.2",
				Visibility:     types.PUBLIC,
				IsolationLevel: types.IsolationLevelService,
				Script:         "echo test",
			},
			cfg:     cfg,
			wantErr: false,
		},
		{
			name: "invalid service visibility",
			service: types.Service{
				Name:           "svc",
				Image:          "img",
				CPU:            "0.2",
				Visibility:     "invalid",
				IsolationLevel: types.IsolationLevelService,
				Script:         "echo test",
			},
			cfg:     cfg,
			wantErr: true,
		},
		{
			name: "valid service isolation level",
			service: types.Service{
				Name:           "svc",
				Image:          "img",
				CPU:            "0.2",
				Visibility:     types.PUBLIC,
				IsolationLevel: types.IsolationLevelUser,
				Script:         "echo test",
			},
			cfg:     cfg,
			wantErr: false,
		},
		{
			name: "kserve service when unsupported",
			service: types.Service{
				Name:           "svc",
				CPU:            "0.2",
				Memory:         "256Mi",
				IsolationLevel: types.IsolationLevelService,
				Visibility:     types.PRIVATE,
				ModelServing: &types.ModelServing{
					Spec: &types.KserveInference{
						Source:      "s3://model",
						ModelFormat: "onnx",
						APIVersion:  "v1",
					},
				},
				Script: "echo test",
			},
			cfg: &types.Config{
				KserveEnable:             false,
				ExposedServicesRouteKind: types.HTTPROUTE,
			},
			wantErr:         true,
			wantErrContains: "not supported",
		},
		{
			name: "kserve service when supported",
			service: types.Service{
				Name:           "svc",
				CPU:            "0.2",
				Memory:         "256Mi",
				IsolationLevel: types.IsolationLevelService,
				Visibility:     types.PRIVATE,
				ModelServing: &types.ModelServing{
					Spec: &types.KserveInference{
						ModelFormat: "onnx",
						Source:      "s3://model",
						APIVersion:  "v2",
					},
				},
			},
			cfg: &types.Config{
				KserveEnable:             true,
				ExposedServicesRouteKind: types.HTTPROUTE,
			},
			wantErr:       false,
			wantKserveTag: true,
		},
		{
			name: "kserve llm service when supported",
			service: types.Service{
				Name:           "svc",
				CPU:            "0.2",
				IsolationLevel: types.IsolationLevelService,
				Visibility:     types.PRIVATE,
				ModelServing: &types.ModelServing{
					Spec: &types.KserveLLMInference{Source: "hf://model"},
				},
			},
			cfg: &types.Config{
				KserveEnable:             true,
				ExposedServicesRouteKind: types.HTTPROUTE,
			},
			wantErr:       false,
			wantKserveTag: true,
		},
		{
			name: "model serving without spec",
			service: types.Service{
				Name:           "svc",
				CPU:            "0.2",
				IsolationLevel: types.IsolationLevelService,
				Visibility:     types.PRIVATE,
				ModelServing:   &types.ModelServing{},
			},
			cfg: &types.Config{
				KserveEnable:             true,
				ExposedServicesRouteKind: types.HTTPROUTE,
			},
			wantErr:         true,
			wantErrContains: "invalid ModelServing service type",
		},
		{
			name: "kserve inference without source",
			service: types.Service{
				Name:           "svc",
				CPU:            "0.2",
				IsolationLevel: types.IsolationLevelService,
				Visibility:     types.PRIVATE,
				ModelServing: &types.ModelServing{
					Spec: &types.KserveInference{ModelFormat: "onnx", APIVersion: "v1"},
				},
			},
			cfg: &types.Config{
				KserveEnable:             true,
				ExposedServicesRouteKind: types.HTTPROUTE,
			},
			wantErr:         true,
			wantErrContains: "model Source is required",
		},
		{
			name: "kserve service with unsupported route kind",
			service: types.Service{
				Name:           "svc",
				CPU:            "0.2",
				IsolationLevel: types.IsolationLevelService,
				Visibility:     types.PRIVATE,
				ModelServing: &types.ModelServing{
					Spec: &types.KserveInference{ModelFormat: "onnx", Source: "s3://model", APIVersion: "v1"},
				},
			},
			cfg: &types.Config{
				KserveEnable:             true,
				ExposedServicesRouteKind: "ingress",
			},
			wantErr:         true,
			wantErrContains: "not supported",
		},
		{
			name: "exposed service with default command true",
			service: types.Service{
				Name:           "svc",
				Image:          "img",
				CPU:            "0.2",
				Memory:         "256Mi",
				Visibility:     types.PRIVATE,
				IsolationLevel: types.IsolationLevelService,
				Expose: types.Expose{
					APIPort:        []int{8080},
					ProbeMode:      "legacy",
					AuthType:       "basic",
					DefaultCommand: true,
				},
			},
			cfg: &types.Config{
				KserveEnable:             false,
				ExposedServicesRouteKind: types.HTTPROUTE,
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateServiceCreation(&tt.service, tt.cfg)
			if tt.wantErr && err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tt.wantErrContains != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErrContains)) {
				t.Fatalf("error = %v, want to contain %q", err, tt.wantErrContains)
			}
			if tt.wantKserveTag && tt.service.Labels["kserve"] != "true" {
				t.Fatalf("expected label kserve=true, got %v", tt.service.Labels)
			}
		})
	}
}

func TestServiceWithSameNameExists(t *testing.T) {
	tests := []struct {
		name          string
		services      []*types.Service
		backendErr    error
		expectedExist bool
		expectErr     bool
	}{
		{
			name:          "service exists",
			services:      []*types.Service{{Name: "svc"}},
			expectedExist: true,
			expectErr:     false,
		},
		{
			name:          "service does not exist",
			services:      []*types.Service{{Name: "other"}},
			expectedExist: false,
			expectErr:     false,
		},
		{
			name:          "not found error treated as not existing",
			backendErr:    k8serr.NewNotFound(schema.GroupResource{Group: "serving.knative.dev", Resource: "services"}, "svc"),
			expectedExist: false,
			expectErr:     false,
		},
		{
			name:          "gone error treated as not existing",
			backendErr:    k8serr.NewGone("resource gone"), //nolint:staticcheck // handlers rely on IsGone, which matches StatusReasonGone
			expectedExist: false,
			expectErr:     false,
		},
		{
			name:          "generic backend error is returned",
			backendErr:    fmt.Errorf("boom"),
			expectedExist: false,
			expectErr:     true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			back := backends.MakeFakeBackend()
			back.Services = tt.services
			if tt.backendErr != nil {
				back.AddError("ListServicesByName", tt.backendErr)
			}

			exists, err := serviceWithSameNameExists("svc", back)
			if (err != nil) != tt.expectErr {
				t.Fatalf("unexpected error state, got err=%v expectErr=%v", err, tt.expectErr)
			}
			if exists != tt.expectedExist {
				t.Fatalf("unexpected exists result, got=%v expected=%v", exists, tt.expectedExist)
			}
		})
	}
}

func TestIsStorageProviderDefined(t *testing.T) {
	providers := &types.StorageProviders{
		MinIO:   map[string]*types.MinIOProvider{"custom": {}},
		S3:      map[string]*types.S3Provider{"s3": {}},
		Onedata: map[string]*types.OnedataProvider{"op": {}},
		WebDav:  map[string]*types.WebDavProvider{"wd": {}},
		Rucio:   map[string]*types.Rucio{"ru": {}},
	}
	tests := []struct {
		name     string
		id       string
		expected bool
	}{
		{types.MinIOName, "custom", true},
		{types.S3Name, "s3", true},
		{types.OnedataName, "op", true},
		{types.WebDavName, "wd", true},
		{types.RucioName, "ru", true},
		{types.MinIOName, "missing", false},
	}

	for _, tt := range tests {
		if isStorageProviderDefined(tt.name, tt.id, providers) != tt.expected {
			t.Fatalf("unexpected result for %s.%s", tt.name, tt.id)
		}
	}
}

func TestMakeCreateHandlerInvalidBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	back := backends.MakeFakeBackend()
	cfg := &types.Config{MinIOProvider: &types.MinIOProvider{}}
	client := testclient.NewSimpleClientset()

	r := gin.New()
	r.POST("/system/services", MakeCreateHandler(cfg, client, back))

	req := httptest.NewRequest(http.MethodPost, "/system/services", strings.NewReader("{invalid json"))
	req.Header.Set("Content-Type", "application/json")
	resp := httptest.NewRecorder()
	r.ServeHTTP(resp, req)

	if resp.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid body, got %d", resp.Code)
	}
}

func TestCheckIdentity(t *testing.T) {
	priv, _ := rsa.GenerateKey(rand.Reader, 1024)
	jwk := buildRSAJWK(&priv.PublicKey)
	vo := "/group/test-vo"
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_, _ = w.Write([]byte(`{"issuer":"` + server.URL + `","userinfo_endpoint":"` + server.URL + `/userinfo","jwks_uri":"` + server.URL + `/keys"}`))
		case "/userinfo":
			_, _ = w.Write([]byte(`{"sub":"user@example.com","group_membership":["` + vo + `"]}`))
		case "/keys":
			_, _ = w.Write([]byte(jwk))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	manager, err := auth.NewOIDCManager(server.URL, "user@example.com", []string{vo})
	if err != nil {
		t.Fatalf("unexpected error creating oidc manager: %v", err)
	}
	config := &types.Config{
		EntitlementURNPrefix: []string{"urn:example:entitlement:"},
	}
	auth.ClusterOidcManagers[server.URL] = manager

	claims := jwt.MapClaims{
		"iss":              server.URL,
		"sub":              "user@example.com",
		"exp":              time.Now().Add(1 * time.Hour).Unix(),
		"iat":              time.Now().Unix(),
		"group_membership": []string{vo},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	rawToken, _ := token.SignedString(priv)

	service := &types.Service{
		VO:     vo,
		Token:  rawToken,
		Labels: map[string]string{},
	}

	if err := checkIdentity(config, service, "Bearer "+rawToken); err != nil {
		t.Fatalf("expected identity check to pass, got %v", err)
	}
	if vo != service.VO {
		t.Fatalf("expected service labels to include vo %q, got %q", vo, service.VO)
	}
}

func buildRSAJWK(pub *rsa.PublicKey) string {
	n := base64.RawURLEncoding.EncodeToString(pub.N.Bytes())
	e := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes())
	return `{"keys":[{"kty":"RSA","alg":"RS256","use":"sig","kid":"test","n":"` + n + `","e":"` + e + `"}]}`
}

func TestValidateVolumeConfig(t *testing.T) {
	tests := []struct {
		name    string
		svcName string
		volume  *types.ServiceVolumeConfig
		wantErr bool
	}{
		{name: "nil volume", svcName: "svc", volume: nil, wantErr: false},
		{name: "valid create volume", svcName: "svc", volume: &types.ServiceVolumeConfig{Size: "1Gi", MountPath: "/data"}, wantErr: false},
		{name: "valid mount existing volume", svcName: "svc", volume: &types.ServiceVolumeConfig{Name: "openclaw-data", MountPath: "/data"}, wantErr: false},
		{name: "missing size and name", svcName: "svc", volume: &types.ServiceVolumeConfig{MountPath: "/data"}, wantErr: true},
		{name: "invalid name", svcName: "svc", volume: &types.ServiceVolumeConfig{Name: "Invalid_Name", MountPath: "/data"}, wantErr: true},
		{name: "invalid size", volume: &types.ServiceVolumeConfig{Size: "abc", MountPath: "/data"}, wantErr: true},
		{name: "relative mount path", volume: &types.ServiceVolumeConfig{Size: "1Gi", MountPath: "data"}, wantErr: true},
		{name: "reserved mount path", volume: &types.ServiceVolumeConfig{Size: "1Gi", MountPath: types.ConfigPath}, wantErr: true},
		{name: "invalid lifecycle for mount", volume: &types.ServiceVolumeConfig{Name: "shared-data", MountPath: "/data", LifecyclePolicy: types.VolumeLifecycleRetain}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := utils.ValidateVolumeConfig(tt.svcName, tt.volume)
			if tt.wantErr && err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}
