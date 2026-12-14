package buckets

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/grycap/oscar/v4/pkg/testsupport"
	"github.com/grycap/oscar/v4/pkg/types"
)

// rollbackRecorder tracks which admin/S3 operations the rollback function
// actually issues against MinIO.
type rollbackRecorder struct {
	mu    sync.Mutex
	calls []string

	// Inject failures per operation.
	failUnsetPolicies bool
	failDeleteBucket  bool
}

func (r *rollbackRecorder) add(call string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, call)
}

func (r *rollbackRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

func newRollbackServer(rec *rollbackRecorder) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r.Method + " " + r.URL.Path)
		switch {
		// UnsetPolicies removes the canned policy then detaches the group.
		case strings.HasPrefix(r.URL.Path, "/minio/admin/v3/remove-canned-policy"):
			if rec.failUnsetPolicies {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
		case strings.HasPrefix(r.URL.Path, "/minio/admin/v3/set-group-or-user-policy"):
			if rec.failUnsetPolicies {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
		case strings.HasPrefix(r.URL.Path, "/minio/admin/v3/info-canned-policy"):
			if rec.failUnsetPolicies {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"PolicyName":"alice","Policy":{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:*"],"Resource":["arn:aws:s3:::new-bucket","arn:aws:s3:::new-bucket/*"]}]}}`))
		// DeleteBucket first removes objects then the bucket.
		case r.Method == http.MethodDelete:
			if rec.failDeleteBucket {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		// ListObjects (for recursive delete inside DeleteBucket).
		case r.Method == http.MethodGet && strings.Contains(r.URL.RawQuery, "list-type"):
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><IsTruncated>false</IsTruncated></ListBucketResult>`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.RawQuery, "location"):
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/">us-east-1</LocationConstraint>`))
		case r.Method == http.MethodGet:
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><IsTruncated>false</IsTruncated></ListBucketResult>`))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
}

func makeTestClient(t *testing.T, server *httptest.Server) (*types.MinIOAdminClient, *types.MinIOProvider) {
	t.Helper()
	endpoint := strings.Replace(server.URL, "127.0.0.1", "localhost", 1)
	provider := &types.MinIOProvider{
		Endpoint:  endpoint,
		Region:    "us-east-1",
		AccessKey: "minioadmin",
		SecretKey: "minioadmin",
		Verify:    false,
	}
	cfg := &types.Config{
		Name:          "oscar",
		MinIOProvider: provider,
	}
	adminClient, err := types.MakeMinIOAdminClient(cfg)
	if err != nil {
		t.Fatalf("MakeMinIOAdminClient: %v", err)
	}
	return adminClient, provider
}

func TestRollbackNewBucket_SkipsPreExistingBucket(t *testing.T) {
	testsupport.SkipIfCannotListen(t)
	rec := &rollbackRecorder{}
	server := newRollbackServer(rec)
	defer server.Close()

	adminClient, provider := makeTestClient(t, server)
	s3Client := provider.GetS3Client()

	bucket := types.MinIOBucket{BucketName: "pre-existing", Owner: "alice"}

	rollbackNewBucket(adminClient, s3Client, bucket, false, false, "test")

	for _, call := range rec.snapshot() {
		if strings.Contains(call, "DELETE") || strings.Contains(call, "remove-canned-policy") {
			t.Fatalf("rollback should not issue destructive calls for pre-existing bucket, got: %v", rec.snapshot())
		}
	}
}

func TestRollbackNewBucket_DeletesNewBucketWithoutPolicies(t *testing.T) {
	testsupport.SkipIfCannotListen(t)
	rec := &rollbackRecorder{}
	server := newRollbackServer(rec)
	defer server.Close()

	adminClient, provider := makeTestClient(t, server)
	s3Client := provider.GetS3Client()

	bucket := types.MinIOBucket{BucketName: "new-bucket", Owner: "alice"}

	rollbackNewBucket(adminClient, s3Client, bucket, true, false, "tagging failure")

	calls := rec.snapshot()
	var sawDelete bool
	for _, call := range calls {
		if strings.Contains(call, "remove-canned-policy") {
			t.Fatalf("should not call UnsetPolicies when policyAttempted=false, got: %v", calls)
		}
		if strings.Contains(call, "DELETE") {
			sawDelete = true
		}
	}
	if !sawDelete {
		t.Fatalf("expected DeleteBucket call, got: %v", calls)
	}
}

func TestRollbackNewBucket_UnsetsPoliciesThenDeletes(t *testing.T) {
	testsupport.SkipIfCannotListen(t)
	rec := &rollbackRecorder{}
	server := newRollbackServer(rec)
	defer server.Close()

	adminClient, provider := makeTestClient(t, server)
	s3Client := provider.GetS3Client()

	bucket := types.MinIOBucket{BucketName: "new-bucket", Owner: "alice"}

	rollbackNewBucket(adminClient, s3Client, bucket, true, true, "policy creation failure")

	calls := rec.snapshot()
	var sawPolicyLookup, sawDelete bool
	for _, call := range calls {
		// UnsetPolicies reads the existing policy via info-canned-policy,
		// then writes the filtered policy via add-canned-policy.
		if strings.Contains(call, "info-canned-policy") || strings.Contains(call, "add-canned-policy") {
			sawPolicyLookup = true
		}
		if strings.Contains(call, "DELETE") {
			sawDelete = true
		}
	}
	if !sawPolicyLookup {
		t.Fatalf("expected UnsetPolicies calls (info-canned-policy + add-canned-policy), got: %v", calls)
	}
	if !sawDelete {
		t.Fatalf("expected DeleteBucket after successful UnsetPolicies, got: %v", calls)
	}
}

func TestRollbackNewBucket_AbortsDeleteWhenUnsetPoliciesFails(t *testing.T) {
	testsupport.SkipIfCannotListen(t)
	rec := &rollbackRecorder{failUnsetPolicies: true}
	server := newRollbackServer(rec)
	defer server.Close()

	adminClient, provider := makeTestClient(t, server)
	s3Client := provider.GetS3Client()

	bucket := types.MinIOBucket{BucketName: "new-bucket", Owner: "alice"}

	rollbackNewBucket(adminClient, s3Client, bucket, true, true, "policy creation failure")

	calls := rec.snapshot()
	for _, call := range calls {
		if strings.Contains(call, "DELETE") {
			t.Fatalf("should NOT delete bucket when UnsetPolicies fails (fail-closed), got: %v", calls)
		}
	}
}
