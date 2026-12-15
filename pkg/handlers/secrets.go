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
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/grycap/oscar/v4/pkg/types"
	"github.com/grycap/oscar/v4/pkg/utils"
	"github.com/grycap/oscar/v4/pkg/utils/auth"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/kubernetes"
)

// MakeGetSecretsHandler godoc
// @Summary Get user secret
// @Description Get the value of a specific secret key of the current user. The secret is read from the user namespace using the user UID.
// @Tags secrets
// @Produce text/plain
// @Param key query string true "Secret key to retrieve"
// @Success 200 {string} string "Secret value"
// @Failure 401 {string} string "Unauthorized"
// @Failure 404 {string} string "Not Found"
// @Failure 500 {string} string "Internal Server Error"
// @Security BasicAuth
// @Security BearerAuth
// @Router /system/secrets [get]
func MakeGetSecretsHandler(back types.ServerlessBackend, kubeClientset kubernetes.Interface, cfg *types.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		uid, ok := getUIDFromRequest(c)
		if !ok {
			return
		}

		namespace := utils.BuildUserNamespace(cfg, uid)
		secretName := utils.SecretUserName(cfg, uid)
		secret, err := utils.GetSecret(secretName, namespace, kubeClientset, nil)

		if err != nil {
			if apierrors.IsNotFound(err) {
				c.Status(http.StatusNotFound)
				return
			}
			c.String(http.StatusInternalServerError, err.Error())
			return
		}

		if key := c.Query("key"); key != "" {
			value, ok := secret.Data[key]
			if !ok {
				c.Status(http.StatusNotFound)
				return
			}
			c.String(http.StatusOK, string(value))
			return
		}

		keys := make([]string, 0, len(secret.Data))
		for key := range secret.Data {
			keys = append(keys, key)
		}
		c.JSON(http.StatusOK, keys)

	}
}

// MakeUpdateSecretsHandler godoc
// @Summary Update user secrets
// @Description Update the values of the given secret keys of the current user. The current user's secret and every requested key must already exist, otherwise the request fails and no value is stored.
// @Tags secrets
// @Accept json
// @Param secrets body map[string]string true "Secrets to update"
// @Success 204
// @Failure 400 {string} string "Bad Request"
// @Failure 401 {string} string "Unauthorized"
// @Failure 404 {string} string "Not Found"
// @Failure 500 {string} string "Internal Server Error"
// @Security BasicAuth
// @Security BearerAuth
// @Router /system/secrets [put]
func MakeUpdateSecretsHandler(back types.ServerlessBackend, kubeClientset kubernetes.Interface, cfg *types.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		uid, ok := getUIDFromRequest(c)
		if !ok {
			return
		}

		var req map[string]string
		if err := c.ShouldBindJSON(&req); err != nil {
			c.String(http.StatusBadRequest, "The secret specification is not valid: %v", err)
			return
		}
		if len(req) == 0 {
			c.String(http.StatusBadRequest, "The secret specification must include at least one key")
			return
		}

		namespace := utils.BuildUserNamespace(cfg, uid)
		secretName := utils.SecretUserName(cfg, uid)
		err := utils.UpdateExistingSecretData(secretName, namespace, req, kubeClientset)
		if err != nil {
			if apierrors.IsNotFound(err) || errors.Is(err, utils.ErrSecretKeyNotFound) {
				c.Status(http.StatusNotFound)
				return
			}
			c.String(http.StatusInternalServerError, err.Error())
			return
		}

		c.Status(http.StatusNoContent)
	}
}

// MakeCreateSecretsHandler godoc
// @Summary Create user secrets
// @Description Add new secret keys to the current user's secret without overwriting existing keys. The secret is created if it does not exist. If any of the requested keys already exists, the request is rejected and no key is stored.
// @Tags secrets
// @Accept json
// @Param secrets body map[string]string true "Secrets to create"
// @Success 204
// @Failure 400 {string} string "Bad Request"
// @Failure 401 {string} string "Unauthorized"
// @Failure 409 {string} string "Conflict"
// @Failure 500 {string} string "Internal Server Error"
// @Security BasicAuth
// @Security BearerAuth
// @Router /system/secrets [post]
func MakeCreateSecretsHandler(back types.ServerlessBackend, kubeClientset kubernetes.Interface, cfg *types.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		uid, ok := getUIDFromRequest(c)
		if !ok {
			return
		}

		var req map[string]string
		if err := c.ShouldBindJSON(&req); err != nil {
			c.String(http.StatusBadRequest, "The secret specification is not valid: %v", err)
			return
		}
		if len(req) == 0 {
			c.String(http.StatusBadRequest, "The secret specification must include at least one key")
			return
		}

		namespace := utils.BuildUserNamespace(cfg, uid)
		secretName := utils.SecretUserName(cfg, uid)
		err := utils.CreateSecretData(secretName, namespace, req, kubeClientset, map[string]string{
			types.ServiceLabelKey:    secretName,
			types.OwnerUserLabelKey:  uid,
			types.NamespaceLabelKey:  namespace,
			types.SecretTypeLabelKey: types.IsolationLevelUser,
		})
		if err != nil {
			if errors.Is(err, utils.ErrSecretKeyAlreadyExists) {
				c.String(http.StatusConflict, err.Error())
				return
			}
			c.String(http.StatusInternalServerError, err.Error())
			return
		}

		c.Status(http.StatusNoContent)
	}
}

// getUIDFromRequest returns the UID of the requesting user, handling both
// bearer and basic authentication. For basic auth requests the UID is empty.
func getUIDFromRequest(c *gin.Context) (string, bool) {
	uid := ""
	var err error
	isBearer := isBearerRequest(c)
	if isBearer {
		uid, err = auth.GetUIDFromContext(c)
		if err != nil {
			c.String(http.StatusUnauthorized, err.Error())
			return "", false
		}
	}
	return uid, true
}

// MakeDeleteSecretsHandler godoc
// @Summary Delete user secret keys
// @Description Remove the given secret keys from the current user's secret. If all the keys of the secret are removed, the secret itself is deleted.
// @Tags secrets
// @Param key query string true "Secret key to remove"
// @Success 204
// @Failure 400 {string} string "Bad Request"
// @Failure 401 {string} string "Unauthorized"
// @Failure 404 {string} string "Not Found"
// @Failure 500 {string} string "Internal Server Error"
// @Security BasicAuth
// @Security BearerAuth
// @Router /system/secrets [delete]
func MakeDeleteSecretsHandler(back types.ServerlessBackend, kubeClientset kubernetes.Interface, cfg *types.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		uid, ok := getUIDFromRequest(c)
		if !ok {
			return
		}

		keys := c.QueryArray("key")
		if len(keys) == 0 {
			c.String(http.StatusBadRequest, "the key query parameter is required")
			return
		}

		namespace := utils.BuildUserNamespace(cfg, uid)
		secretName := utils.SecretUserName(cfg, uid)
		err := utils.DeleteSecretData(secretName, namespace, keys, kubeClientset)
		if err != nil {
			if apierrors.IsNotFound(err) || errors.Is(err, utils.ErrSecretKeyNotFound) {
				c.Status(http.StatusNotFound)
				return
			}
			c.String(http.StatusInternalServerError, err.Error())
			return
		}

		c.Status(http.StatusNoContent)
	}
}
