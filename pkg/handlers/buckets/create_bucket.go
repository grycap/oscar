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

package buckets

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"

	"github.com/aws/aws-sdk-go/service/s3"
	"github.com/gin-gonic/gin"
	objectstorage "github.com/grycap/oscar/v4/pkg/backends/object_storage"
	"github.com/grycap/oscar/v4/pkg/handlers"
	"github.com/grycap/oscar/v4/pkg/types"
	"github.com/grycap/oscar/v4/pkg/utils"
	"github.com/grycap/oscar/v4/pkg/utils/auth"
	"k8s.io/client-go/kubernetes"
)

const (
	createPath = "/system/buckets"
)

// Custom logger
var createLogger = log.New(os.Stdout, "[CREATE-BUCKETS-HANDLER] ", log.Flags())

// MakeCreateHandler godoc
// @Summary Create bucket
// @Description Create a user MinIO bucket with the desired visibility.
// @Tags buckets
// @Accept json
// @Param bucket body types.MinIOBucket true "Bucket definition"
// @Success 201 {string} string "Created"
// @Failure 400 {string} string "Bad Request"
// @Failure 401 {string} string "Unauthorized"
// @Failure 500 {string} string "Internal Server Error"
// @Security BasicAuth
// @Security BearerAuth
// @Router /system/buckets [post]
func MakeCreateHandler(cfg *types.Config, kubeClientset kubernetes.Interface) gin.HandlerFunc {
	return func(c *gin.Context) {
		var uid string
		var bucket types.MinIOBucket
		if err := c.ShouldBindJSON(&bucket); err != nil {
			c.String(http.StatusBadRequest, fmt.Sprintf("The Bucket specification is not valid: %v", err))
			return
		}
		if err := bucket.Validate(); err != nil {
			c.String(http.StatusBadRequest, fmt.Sprintf("The Bucket specification is not valid: %v", err))
			return
		}

		// Determine admin status from the request — request-scoped, not shared
		// across goroutines. A request is considered admin (basic-auth) when the
		// Authorization header does not carry a Bearer token.
		isAdminUser := false
		uid = cfg.Name

		authHeader := c.GetHeader("Authorization")
		if len(strings.Split(authHeader, "Bearer")) == 1 {
			isAdminUser = true
		}

		if !isAdminUser {
			var err error
			uid, err = auth.GetUIDFromContext(c)
			if err != nil {
				c.String(http.StatusInternalServerError, fmt.Sprintln(err))
				return
			}
		}

		if uid == "" {
			c.String(http.StatusInternalServerError, fmt.Sprintln("Couldn't find user identification"))
			return
		}
		var minIOQuota *types.MinIOQuotaUpdate
		if kubeClientset != nil && !isAdminUser && cfg.MinIOQuotaEnabled {
			quota, _, err := handlers.GetMinIOQuotaConfig(c.Request.Context(), cfg, kubeClientset, uid)
			if err != nil {
				c.String(http.StatusInternalServerError, fmt.Sprintf("Error reading MinIO quota: %v", err))
				return
			}
			minIOQuota = quota
		}

		bucket.Owner = uid
		// Use admin MinIO client for the bucket creation
		s3Client := cfg.MinIOProvider.GetS3Client()
		objectStorageIAM, err := objectstorage.MakeObjectStorageIAM(cfg)
		if err != nil {
			c.String(http.StatusInternalServerError, fmt.Sprintf("Error creating MinIO admin client: %v", err))
			return
		}

		path := strings.Trim(bucket.BucketName, " /")
		// Split buckets and folders from path
		splitPath := strings.SplitN(path, "/", 2)
		// Serialize concurrent bucket creations of the same user around the
		// quota check so they cannot all pass the count check and overtake it.
		// The lock is distributed (Kubernetes Lease) so it also serializes
		// across manager replicas.
		var lock *handlers.MinIOBucketQuotaLock
		defer func() {
			if releaseErr := handlers.ReleaseMinIOBucketQuota(c.Request.Context(), kubeClientset, lock); releaseErr != nil {
				createLogger.Printf("Error releasing MinIO bucket quota lock for user %s: %v", uid, releaseErr)
			}
		}()
		if minIOQuota != nil {
			var ok bool
			lock, ok = handlers.AcquireMinIOBucketQuotaLockForRequest(c, kubeClientset, cfg, uid, objectStorageIAM.GetClient(c.Request.Context()), minIOQuota, []string{splitPath[0]})
			if !ok {
				return
			}
		}
		storageClient := objectStorageIAM.GetClient(c.Request.Context())

		// Check whether the bucket already exists before we call CreateS3Path,
		// because CreateS3Path returns nil for BucketAlreadyOwnedByYou. We must
		// only roll back buckets that THIS request actually created — deleting a
		// pre-existing bucket would destroy user data.
		_, headErr := s3Client.HeadBucket(&s3.HeadBucketInput{Bucket: &splitPath[0]})
		bucketExistedBefore := headErr == nil

		if err := storageClient.CreateS3Path(s3Client, splitPath, false); err != nil {
			c.String(http.StatusBadRequest, fmt.Sprintf("Error creating bucket with name '%s': %v", splitPath[0], err))
			return
		}

		// policiesApplied tracks whether SetPolicies succeeded, so rollback
		// can also revert IAM grants and avoid stale ARN-based access.
		policiesApplied := false

		// cleanupBucket rolls back the bucket that was just created if any of
		// the subsequent configuration steps (tagging, quota, policies) fail.
		// This prevents orphaned, owner-less buckets from escaping the quota
		// count (see specs/007-bucket-quotas FR-008/FR-022). The rollback is
		// skipped when the bucket already existed before this request to avoid
		// destroying pre-existing user data.
		cleanupBucket := func(reason string) {
			if bucketExistedBefore {
				createLogger.Printf("Skipping rollback for pre-existing bucket '%s' after %s", splitPath[0], reason)
				return
			}
			// Revert IAM policies first if they were applied, then delete the
			// bucket — mirrors the normal delete path (DeleteMinIOBuckets).
			if policiesApplied {
				if unsetErr := storageClient.UnsetPolicies(bucket); unsetErr != nil {
					createLogger.Printf("Rollback: failed to unset policies for bucket '%s': %v", splitPath[0], unsetErr)
				}
			}
			if delErr := storageClient.DeleteBucket(s3Client, splitPath[0]); delErr != nil {
				createLogger.Printf("Rollback failed for bucket '%s' after %s: %v", splitPath[0], reason, delErr)
			} else {
				createLogger.Printf("Rolled back bucket '%s' after %s", splitPath[0], reason)
			}
		}

		ownerName := "oscar"
		if !isAdminUser {
			ownerName = auth.GetUserNameFromContext(c)
			ownerName = utils.RemoveAccents(ownerName)
		}
		// If not specified default visibility is PRIVATE
		if strings.ToLower(bucket.Visibility) == "" {
			bucket.Visibility = types.PRIVATE
		}
		if minIOQuota != nil && minIOQuota.StoragePerBucket != "" {
			bucket.StorageQuota = &types.MinIOQuota{Max: minIOQuota.StoragePerBucket, Source: "configured"}
		}

		// Bucket metadata for filtering
		tags := utils.BucketTags(bucket, ownerName)

		if err := storageClient.SetTags(splitPath[0], tags); err != nil {
			cleanupBucket("tagging failure")
			c.String(http.StatusBadRequest, fmt.Sprintf("Error tagging bucket: %v", err))
			return
		}
		if minIOQuota != nil && minIOQuota.StoragePerBucket != "" {
			if err := storageClient.SetBucketStorageQuota(splitPath[0], minIOQuota.StoragePerBucket); err != nil {
				cleanupBucket("storage quota failure")
				c.String(http.StatusInternalServerError, fmt.Sprintf("Error setting bucket quota: %v", err))
				return
			}
		}
		// If not specified default visibility is PRIVATE
		if strings.ToLower(bucket.Visibility) == "" {
			bucket.Visibility = types.PRIVATE
		}
		if uid != cfg.Username {
			err := storageClient.SetPolicies(bucket)
			if err != nil {
				cleanupBucket("policy creation failure")
				c.String(http.StatusInternalServerError, fmt.Sprintf("Error creating policies for bucket: %v", err))
				return
			}
			policiesApplied = true
		}

		createLogger.Printf("%s | %v | %s | %s | %s", "POST", 200, createPath, uid, bucket.BucketName)
		c.Status(http.StatusCreated)
	}

}
