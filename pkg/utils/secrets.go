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

package utils

import (
	"context"
	stderrors "errors"
	"fmt"
	"log"
	"regexp"
	"strings"

	"github.com/grycap/oscar/v4/pkg/types"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	labelsv1 "k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes"
)

const (
	secretUserPrefix = "secret-user"
)

// ErrSecretKeyNotFound indicates that one of the requested keys does not
// exist in the secret.
var ErrSecretKeyNotFound = fmt.Errorf("secret key not found")

// ErrSecretKeyAlreadyExists indicates that one of the requested keys already
// exists in the secret.
var ErrSecretKeyAlreadyExists = stderrors.New("secret key already exists")

func CreateSecret(secretName string, namespace string, secretData map[string]string, kubeClientset kubernetes.Interface, labels map[string]string) error {
	secret := getPodSecretSpec(secretName, secretData, namespace, labels)
	_, err := kubeClientset.CoreV1().Secrets(namespace).Create(context.TODO(), &secret, metav1.CreateOptions{})
	if err != nil {
		return err
	}
	return nil
}

func UpdateSecretData(secretName string, namespace string, secretData map[string]string, kubeClientset kubernetes.Interface, labels map[string]string) error {
	secret := getPodSecretSpec(secretName, secretData, namespace, labels)
	_, err := kubeClientset.CoreV1().Secrets(namespace).Update(context.TODO(), &secret, metav1.UpdateOptions{})
	if err != nil {
		return err
	}
	return nil
}

func DeleteSecret(secretName string, namespace string, kubeClientset kubernetes.Interface) error {
	if SecretExists(secretName, namespace, kubeClientset, nil) {
		errSecret := kubeClientset.CoreV1().Secrets(namespace).Delete(context.TODO(), secretName, metav1.DeleteOptions{})
		if errSecret != nil {
			return errSecret
		}
	}
	return nil
}

func SecretExists(name string, namespace string, kubeClientset kubernetes.Interface, labels map[string]string) bool {
	if len(labels) > 0 {
		// If labels are provided, check if a secret with the given name and labels exists
		secrets, err := kubeClientset.CoreV1().Secrets(namespace).List(context.TODO(), metav1.ListOptions{
			LabelSelector: labelsv1.Set(labels).AsSelector().String(),
		})
		if err != nil {
			log.Printf("Error listing secrets: %v", err)
			return false
		}
		for _, secret := range secrets.Items {
			if secret.Name == name {
				return true
			}
		}
		return false
	}
	_, err := kubeClientset.CoreV1().Secrets(namespace).Get(context.TODO(), name, metav1.GetOptions{})
	return !errors.IsNotFound(err)
}

// GetSecret returns the Kubernetes Secret with the given name and namespace.
func GetSecret(secretName string, namespace string, kubeClientset kubernetes.Interface, labels map[string]string) (*v1.Secret, error) {
	return kubeClientset.CoreV1().Secrets(namespace).Get(context.TODO(), secretName, metav1.GetOptions{})
}

// MergeSecretData merges the given key-value pairs into the secret with the
// given name and namespace. The secret is created if it does not exist and
// existing keys that are not present in secretData are preserved.
func MergeSecretData(secretName string, namespace string, secretData map[string]string, kubeClientset kubernetes.Interface, labels map[string]string) error {
	secret, err := kubeClientset.CoreV1().Secrets(namespace).Get(context.TODO(), secretName, metav1.GetOptions{})
	if err != nil {
		if errors.IsNotFound(err) {
			return CreateSecret(secretName, namespace, secretData, kubeClientset, labels)
		}
		return err
	}

	if secret.Data == nil {
		secret.Data = map[string][]byte{}
	}
	for k, v := range secretData {
		secret.Data[k] = []byte(v)
	}
	secret.StringData = nil

	_, err = kubeClientset.CoreV1().Secrets(namespace).Update(context.TODO(), secret, metav1.UpdateOptions{})
	return err
}

// CreateSecretData adds the given key-value pairs to the secret with the
// given name and namespace without overwriting existing keys. The secret is
// created if it does not exist. If any of the requested keys already exists
// in the secret, no key is stored and ErrSecretKeyAlreadyExists is returned.
func CreateSecretData(secretName string, namespace string, secretData map[string]string, kubeClientset kubernetes.Interface, labels map[string]string) error {
	secret, err := kubeClientset.CoreV1().Secrets(namespace).Get(context.TODO(), secretName, metav1.GetOptions{})
	if err != nil {
		if !errors.IsNotFound(err) {
			return err
		}
		return CreateSecret(secretName, namespace, secretData, kubeClientset, labels)
	}

	for key := range secretData {
		if _, found := secret.Data[key]; found {
			return fmt.Errorf("%w: %s", ErrSecretKeyAlreadyExists, key)
		}
	}

	if secret.Data == nil {
		secret.Data = map[string][]byte{}
	}
	for k, v := range secretData {
		secret.Data[k] = []byte(v)
	}
	secret.StringData = nil

	_, err = kubeClientset.CoreV1().Secrets(namespace).Update(context.TODO(), secret, metav1.UpdateOptions{})
	return err
}

// UpdateExistingSecretData updates the values of the given keys in the
// secret with the given name and namespace. The secret and every key must
// already exist, otherwise the operation fails and no value is stored.
func UpdateExistingSecretData(secretName string, namespace string, secretData map[string]string, kubeClientset kubernetes.Interface) error {
	secret, err := kubeClientset.CoreV1().Secrets(namespace).Get(context.TODO(), secretName, metav1.GetOptions{})
	if err != nil {
		return err
	}

	for key := range secretData {
		if _, found := secret.Data[key]; !found {
			return fmt.Errorf("%w: %s", ErrSecretKeyNotFound, key)
		}
	}

	if secret.Data == nil {
		secret.Data = map[string][]byte{}
	}
	for k, v := range secretData {
		secret.Data[k] = []byte(v)
	}
	secret.StringData = nil

	_, err = kubeClientset.CoreV1().Secrets(namespace).Update(context.TODO(), secret, metav1.UpdateOptions{})
	return err
}

// DeleteSecretData removes the given keys from the secret with the given
// name and namespace. If all the keys of the secret are removed, the secret
// itself is deleted. Keys that do not exist in the secret are reported with
// ErrSecretKeyNotFound.
func DeleteSecretData(secretName string, namespace string, keys []string, kubeClientset kubernetes.Interface) error {
	seen := make(map[string]struct{}, len(keys))
	unique := make([]string, 0, len(keys))
	for _, key := range keys {
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		unique = append(unique, key)
	}

	secret, err := kubeClientset.CoreV1().Secrets(namespace).Get(context.TODO(), secretName, metav1.GetOptions{})
	if err != nil {
		return err
	}

	for _, key := range unique {
		if _, found := secret.Data[key]; !found {
			return fmt.Errorf("%w: %s", ErrSecretKeyNotFound, key)
		}
		delete(secret.Data, key)
	}

	if len(secret.Data) == 0 {
		err = kubeClientset.CoreV1().Secrets(namespace).Delete(context.TODO(), secretName, metav1.DeleteOptions{})
	} else {
		_, err = kubeClientset.CoreV1().Secrets(namespace).Update(context.TODO(), secret, metav1.UpdateOptions{})
	}
	if err != nil && errors.IsNotFound(err) {
		// The secret may have been deleted in the meantime.
		return nil
	}
	return err
}

func getPodSecretSpec(secretName string, secretData map[string]string, namespace string, labels map[string]string) v1.Secret {
	inmutable := false
	secretDef := v1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      secretName,
			Namespace: namespace,
		},
		Immutable:  &inmutable,
		StringData: secretData,
	}
	if len(labels) > 0 {
		secretDef.Labels = make(map[string]string)
		for k, v := range labels {
			secretDef.Labels[k] = v

		}
	}
	return secretDef

}

func RefreshTokenSecretName(serviceName string) string {
	if serviceName == "" {
		return ""
	}
	return serviceName
}

func SecretUserName(cfg *types.Config, owner string) string {
	if cfg == nil {
		return ""
	}

	if owner == "" || owner == types.DefaultOwner {
		//return secretUserPrefix + "-" + types.DefaultOwner
		return "secret-user-admin"
	}
	hash := ownerHash(owner)
	sanitized := sanitizeOwner(owner)

	maxSuffixLen := maxNamespaceLength - len(secretUserPrefix) - 1
	if maxSuffixLen <= 0 {
		// Prefix already uses all the available length; fall back to hash only
		return truncateLabel(fmt.Sprintf("%s-%s", secretUserPrefix, hash), maxNamespaceLength)
	}

	if len(sanitized) == 0 {
		return fmt.Sprintf("%s-%s", secretUserPrefix, truncateLabel(hash, maxSuffixLen))
	}

	if len(sanitized) > maxSuffixLen {
		sanitized = truncateLabel(sanitized, maxSuffixLen)
	}

	if len(sanitized) == maxSuffixLen {
		return fmt.Sprintf("%s-%s", secretUserPrefix, sanitized)
	}

	remaining := maxSuffixLen - len(sanitized) - len(namespaceHashPaddingDivider)
	if remaining <= 0 {
		return fmt.Sprintf("%s-%s", secretUserPrefix, sanitized)
	}

	return fmt.Sprintf("%s-%s%s%s", secretUserPrefix, sanitized, namespaceHashPaddingDivider, truncateLabel(hash, remaining))
}

func SecretDetectedPattern(secrets map[string]string, cfg *types.Config, uid string, kubeClientset kubernetes.Interface, labels map[string]string) {
	globalSecret, err := GetSecret(SecretUserName(cfg, uid), BuildUserNamespace(cfg, uid), kubeClientset, labels)
	if err != nil {
		log.Printf("Error getting global secret: %v", err)
		return
	}
	globalSecretValues := globalSecret.Data

	for key, value := range secrets {
		isJinja, jinjaVars := ParseJinjaVariable(value)
		if isJinja {
			log.Printf("Jinja variable detected in key: %s", key)
			log.Printf("Jinja variable parts: %v", jinjaVars)
			if len(jinjaVars) == 2 && jinjaVars[0] == "oscar" {
				secretKey := jinjaVars[1]
				if secretValue, exists := globalSecretValues[secretKey]; exists {
					secrets[key] = string(secretValue)
					log.Printf("Replaced value for key '%s' with secret value from global secret.\n", key)
				} else {
					log.Printf("Secret key '%s' not found in global secret.\n", secretKey)
				}
			}
		}
	}
}

func ParseJinjaVariable(input string) (bool, []string) {
	re := regexp.MustCompile(`^\{\{\s*([a-zA-Z_][a-zA-Z0-9_]*(?:\.[a-zA-Z_][a-zA-Z0-9_]*)*)\s*\}\}$`)

	matches := re.FindStringSubmatch(strings.TrimSpace(input))

	if len(matches) != 2 {
		return false, nil
	}

	return true, strings.Split(matches[1], ".")
}
