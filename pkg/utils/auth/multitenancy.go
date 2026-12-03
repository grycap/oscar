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

package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"log"
	"os"
	"regexp"
	"strings"

	"github.com/grycap/oscar/v4/pkg/utils"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

const ServicesNamespace = "oscar-svc"
const ServiceLabelLength = 8
const AccessKey = "accessKey"
const SecretKey = "secretKey"
const OIDCUID = "oidc_uid"

var mcLogger = log.New(os.Stdout, "[OIDC-AUTH] ", log.Flags())

type MultitenancyConfig struct {
	kubeClientset kubernetes.Interface
	owner_uid     string
	usersCache    []string
}

func NewMultitenancyConfig(kubeClientset kubernetes.Interface, uid string) *MultitenancyConfig {
	return &MultitenancyConfig{
		kubeClientset: kubeClientset,
		owner_uid:     uid,
		usersCache:    []string{},
	}
}

// TODO periodically check that the users stored on cache still exist on MinIO (cronjob)
/* func (mc *MultitenancyConfig) UpdateCacheStatus() {
	// 1. List users on MinIO
	// 2. List secrets
	// 3. Compare both lists and delete from secrets the missmatchs
	// 4. updateCache
} */

func (mc *MultitenancyConfig) UpdateCache(uid string) {
	mc.usersCache = append(mc.usersCache, uid)
}

func (mc *MultitenancyConfig) ClearCache() {
	// TODO delete associated secrets
	mc.usersCache = nil
}

// UserExists checks if a MinIO user has been created and stored on cache.
func (mc *MultitenancyConfig) UserExists(uid string) bool {
	if len(mc.usersCache) > 1 {
		// If the cache has users search for the uid
		for _, cacheUID := range mc.usersCache {
			if cacheUID == uid {
				return true
			}
		}
	}
	// If the container has been restarted a user can exist
	// but not be on the cache due to lack of persistence
	secretName := FormatUID(uid)
	secret, err := mc.kubeClientset.CoreV1().Secrets(ServicesNamespace).Get(context.TODO(), secretName, metav1.GetOptions{})
	if err != nil {
		return false
	}
	if secret != nil {
		mc.UpdateCache(uid)
		return true
	}

	return false
}

func (mc *MultitenancyConfig) CheckUsersInCache(uids []string) []string {
	var notFoundUsers []string
	var found bool

	if len(mc.usersCache) == 0 {
		secrets, _ := mc.kubeClientset.CoreV1().Secrets(ServicesNamespace).List(context.TODO(), metav1.ListOptions{})
		if secrets != nil {
			for _, s := range secrets.Items {
				mc.UpdateCache(s.Name)
			}
		}
	}

	for _, uid := range uids {
		found = mc.UserExists(uid)
		if !found {
			notFoundUsers = append(notFoundUsers, uid)
		}
	}
	return notFoundUsers
}

func (mc *MultitenancyConfig) CreateSecretForOIDC(uid string, sk string) error {
	secretData := map[string]string{
		OIDCUID:   uid,
		AccessKey: uid,
		SecretKey: sk,
	}
	err := utils.CreateSecret(FormatUID(uid), ServicesNamespace, secretData, mc.kubeClientset, nil)
	if err != nil {
		return err
	}

	mc.UpdateCache(uid)
	return nil
}

func (mc *MultitenancyConfig) GetUserCredentials(uid string) (string, string, error) {
	//fmt.Println("+++++++++")
	//fmt.Println(uid)
	//fmt.Println("+++++++")
	secretName := FormatUID((uid))
	secret, err := mc.kubeClientset.CoreV1().Secrets(ServicesNamespace).Get(context.TODO(), secretName, metav1.GetOptions{})
	if err != nil {
		return "", "", err
	}

	encodedData := secret.Data
	access_key := string(encodedData[AccessKey])
	secret_key := string(encodedData[SecretKey])

	if access_key != "" && secret_key != "" {
		return access_key, secret_key, nil
	}
	return "", "", fmt.Errorf("error decoding secret data")
}

func (mc *MultitenancyConfig) EnsureSecretInNamespace(uid string, namespace string) error {
	if namespace == "" || namespace == ServicesNamespace {
		return nil
	}

	uid = strings.TrimSpace(uid)
	if uid == "" {
		return nil
	}

	secretName := FormatUID(uid)
	if _, err := mc.kubeClientset.CoreV1().Secrets(namespace).Get(context.TODO(), secretName, metav1.GetOptions{}); err == nil {
		return nil
	} else if !apierrors.IsNotFound(err) {
		return err
	}

	baseSecret, err := mc.kubeClientset.CoreV1().Secrets(ServicesNamespace).Get(context.TODO(), secretName, metav1.GetOptions{})
	if err != nil {
		return err
	}

	newSecret := &v1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:        secretName,
			Namespace:   namespace,
			Labels:      map[string]string{},
			Annotations: map[string]string{},
		},
		Data: mapCopy(baseSecret.Data),
		Type: baseSecret.Type,
	}

	for k, v := range baseSecret.Labels {
		newSecret.Labels[k] = v
	}
	for k, v := range baseSecret.Annotations {
		newSecret.Annotations[k] = v
	}

	if _, err := mc.kubeClientset.CoreV1().Secrets(namespace).Create(context.TODO(), newSecret, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
		return err
	}

	return nil
}

func mapCopy(src map[string][]byte) map[string][]byte {
	if src == nil {
		return nil
	}
	dst := make(map[string][]byte, len(src))
	for k, v := range src {
		if v != nil {
			copied := make([]byte, len(v))
			copy(copied, v)
			dst[k] = copied
		} else {
			dst[k] = nil
		}
	}
	return dst
}

func GenerateRandomKey(length int) (string, error) {
	key := make([]byte, length)
	_, err := rand.Read(key)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(key), nil
}

func FormatUID(uid string) string {
	uidr, _ := regexp.Compile("[0-9a-z]+@")
	idx := uidr.FindStringIndex(uid)
	// If the regex is not matched assume it is not an EGI uid
	// and return the original string
	if idx == nil {
		return uid
	}
	return uid[0 : idx[1]-1]
}
