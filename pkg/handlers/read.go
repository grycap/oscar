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
	"context"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/grycap/oscar/v4/pkg/backends/resources"
	"github.com/grycap/oscar/v4/pkg/types"
	"github.com/grycap/oscar/v4/pkg/utils"
	"github.com/grycap/oscar/v4/pkg/utils/auth"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/kubernetes"
)

// MakeReadHandler godoc
// @Summary Read service
// @Description Get details of a specific service.
// @Tags services
// @Produce json
// @Param serviceName path string true "Service name"
// @Param include query string false "Optional expansions (for example: deployment)"
// @Success 200 {object} types.Service
// @Failure 401 {string} string "Unauthorized"
// @Failure 404 {string} string "Not Found"
// @Failure 500 {string} string "Internal Server Error"
// @Security BasicAuth
// @Security BearerAuth
// @Router /system/services/{serviceName} [get]
func MakeReadHandler(back types.ServerlessBackend, kubeClientset kubernetes.Interface, cfg *types.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		serviceName, ok := validateServiceName(c, c.Param("serviceName"))
		if !ok {
			c.String(http.StatusBadRequest, serviceName)
			return
		}

		service, err := back.ReadService("", serviceName)
		authHeader := c.GetHeader("Authorization")
		includeDeployment := includeQueryContains(c.Query("include"), "deployment")

		if err != nil {
			// Check if error is caused because the service is not found
			if errors.IsNotFound(err) || errors.IsGone(err) {
				c.Status(http.StatusNotFound)
			} else {
				c.String(http.StatusInternalServerError, err.Error())
			}
			return
		}
		setVolumeStatus(back, service)
		if includeDeployment {
			if err := setDeploymentSummary(back, kubeClientset, cfg, service); err != nil {
				c.String(http.StatusInternalServerError, err.Error())
				return
			}
		}
		if len(strings.Split(authHeader, "Bearer")) > 1 {
			uid, err := auth.GetUIDFromContext(c)
			if err != nil {
				c.String(http.StatusInternalServerError, fmt.Sprintln(err))
			}
			/*setVolumeStatus(back, service)
			if includeDeployment {
				if err := setDeploymentSummary(back, kubeClientset, cfg, service); err != nil {
					c.String(http.StatusInternalServerError, err.Error())
					return
				}
			}*/
			addSecretsToServiceIfOwner(back, service, uid, kubeClientset)

			switch service.Visibility {
			case types.PUBLIC:
				service.HideSensitiveInfoIfNotOwner(uid)
				c.JSON(http.StatusOK, service)
				return
			case types.PRIVATE:
				if service.Owner == uid {
					c.JSON(http.StatusOK, service)
					return
				}
			case types.RESTRICTED:
				if service.Owner == uid || slices.Contains(service.AllowedUsers, uid) {
					service.HideSensitiveInfoIfNotOwner(uid)
					c.JSON(http.StatusOK, service)
					return
				}
			default:
				c.String(http.StatusForbidden, "User %s doesn't have permision to get this service", uid)
				return
			}
			c.String(http.StatusForbidden, "User %s doesn't have permision to get this service", uid)
			return
		} else {
			/*setVolumeStatus(back, service)
			if includeDeployment {
				if err := setDeploymentSummary(back, kubeClientset, cfg, service); err != nil {
					c.String(http.StatusInternalServerError, err.Error())
					return
				}
			}*/
			c.JSON(http.StatusOK, service)
		}
	}
}

func setVolumeStatus(back types.ServerlessBackend, service *types.Service) {
	if service == nil {
		return
	}
	if service.Volume == nil {
		service.VolumeStatus = types.ServiceVolumeStatus{Enabled: false}
		return
	}
	service.VolumeStatus = types.ServiceVolumeStatus{
		Enabled: true,
		Name:    service.GetVolumeName(),
		Phase:   types.VolumePhasePending,
	}
	if service.Namespace == "" {
		return
	}
	volume, err := resources.GetManagedVolume(context.TODO(), back.GetKubeClientset(), service.Namespace, service.GetVolumeName())
	if err != nil {
		service.VolumeStatus.Phase = types.VolumePhaseError
		service.VolumeStatus.Error = err.Error()
		return
	}
	service.VolumeStatus.Phase = volume.Status.Phase
}

func addSecretsToServiceIfOwner(back types.ServerlessBackend, service *types.Service, uid string, kubeClientset kubernetes.Interface) {
	if uid != "" && uid == service.Owner && service.Environment.Secrets != nil && len(service.Environment.Secrets) >= 0 {
		secret, err := utils.GetSecret(service.Name, service.Namespace, kubeClientset, nil)
		if err != nil {
			if errors.IsNotFound(err) {
				log.Printf("secret %s/%s not found for service %s", service.Name, service.Namespace, service.Name)
			} else {
				log.Printf("error reading secrets for service %s/%s: %v", service.Namespace, service.Name, err)
				return
			}
		} else {
			values := make(map[string]string, len(secret.Data))
			for k := range secret.Data {
				values[k] = string(secret.Data[k])
			}
			service.Environment.Secrets = values
		}
	}
}
