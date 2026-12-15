package utils

import (
	"errors"
	"testing"

	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestSecretCRUD(t *testing.T) {
	client := fake.NewSimpleClientset()
	namespace := "oscar-svc"
	data := map[string]string{"api-key": "value"}

	if err := CreateSecret("test-secret", namespace, data, client, nil); err != nil {
		t.Fatalf("CreateSecret error: %v", err)
	}
	if !SecretExists("test-secret", namespace, client, nil) {
		t.Fatalf("expected secret to exist after creation")
	}

	updated := map[string]string{"api-key": "updated"}
	if err := UpdateSecretData("test-secret", namespace, updated, client, nil); err != nil {
		t.Fatalf("UpdateSecretData error: %v", err)
	}

	if _, err := client.CoreV1().Secrets(namespace).Get(t.Context(), "test-secret", metav1.GetOptions{}); err != nil {
		t.Fatalf("failed retrieving secret after update: %v", err)
	}

	if err := DeleteSecret("test-secret", namespace, client); err != nil {
		t.Fatalf("DeleteSecret error: %v", err)
	}
	if SecretExists("test-secret", namespace, client, nil) {
		t.Fatalf("expected secret to be removed")
	}
}

func TestMergeSecretData(t *testing.T) {
	client := fake.NewSimpleClientset()
	namespace := "oscar-svc"

	// Seed the secret with Data directly, mimicking the apiserver materializing
	// StringData into Data after a CreateSecret call.
	if _, err := client.CoreV1().Secrets(namespace).Create(t.Context(), &v1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "merge-secret", Namespace: namespace},
		Data:       map[string][]byte{"key1": []byte("value1")},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("seed secret error: %v", err)
	}

	if err := MergeSecretData("merge-secret", namespace, map[string]string{"key2": "value2"}, client, nil); err != nil {
		t.Fatalf("MergeSecretData error: %v", err)
	}

	secret, err := GetSecret("merge-secret", namespace, client, nil)
	if err != nil {
		t.Fatalf("GetSecret error: %v", err)
	}
	if string(secret.Data["key1"]) != "value1" {
		t.Fatalf("expected existing key to be preserved, got %q", string(secret.Data["key1"]))
	}
	if string(secret.Data["key2"]) != "value2" {
		t.Fatalf("expected new key to be merged, got %q", string(secret.Data["key2"]))
	}
}

func TestMergeSecretDataCreatesSecret(t *testing.T) {
	client := fake.NewSimpleClientset()
	namespace := "oscar-svc"

	if err := MergeSecretData("new-secret", namespace, map[string]string{"key1": "value1"}, client, nil); err != nil {
		t.Fatalf("MergeSecretData error: %v", err)
	}
	if !SecretExists("new-secret", namespace, client, nil) {
		t.Fatalf("expected secret to be created")
	}
}

func TestGetSecretNotFound(t *testing.T) {
	client := fake.NewSimpleClientset()
	_, err := GetSecret("missing", "oscar-svc", client, nil)
	if err == nil {
		t.Fatalf("expected error for missing secret")
	}
}

func TestCreateSecretDataCreatesSecret(t *testing.T) {
	client := fake.NewSimpleClientset()
	namespace := "oscar-svc"

	if err := CreateSecretData("new-secret", namespace, map[string]string{"key1": "value1"}, client, nil); err != nil {
		t.Fatalf("CreateSecretData error: %v", err)
	}
	if !SecretExists("new-secret", namespace, client, nil) {
		t.Fatalf("expected secret to be created")
	}
}

func TestCreateSecretDataRejectsExistingKeys(t *testing.T) {
	client := fake.NewSimpleClientset()
	namespace := "oscar-svc"

	// Seed the secret with Data directly, mimicking the apiserver materializing
	// StringData into Data after a CreateSecret call.
	if _, err := client.CoreV1().Secrets(namespace).Create(t.Context(), &v1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "existing-secret", Namespace: namespace},
		Data:       map[string][]byte{"key1": []byte("value1")},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("seed secret error: %v", err)
	}

	err := CreateSecretData("existing-secret", namespace, map[string]string{"key1": "other", "key2": "value2"}, client, nil)
	if !errors.Is(err, ErrSecretKeyAlreadyExists) {
		t.Fatalf("expected ErrSecretKeyAlreadyExists, got %v", err)
	}

	secret, err := client.CoreV1().Secrets(namespace).Get(t.Context(), "existing-secret", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("failed retrieving secret after create: %v", err)
	}
	if string(secret.Data["key1"]) != "value1" {
		t.Fatalf("expected the existing key to be preserved, got %q", string(secret.Data["key1"]))
	}
	if _, found := secret.Data["key2"]; found {
		t.Fatal("expected the new key to not be stored on conflict")
	}
}

func TestUpdateExistingSecretData(t *testing.T) {
	client := fake.NewSimpleClientset()
	namespace := "oscar-svc"

	if _, err := client.CoreV1().Secrets(namespace).Create(t.Context(), &v1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "upd-secret", Namespace: namespace},
		Data:       map[string][]byte{"key1": []byte("value1")},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("seed secret error: %v", err)
	}

	if err := UpdateExistingSecretData("upd-secret", namespace, map[string]string{"key1": "updated"}, client); err != nil {
		t.Fatalf("UpdateExistingSecretData error: %v", err)
	}

	secret, err := client.CoreV1().Secrets(namespace).Get(t.Context(), "upd-secret", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("failed retrieving secret after update: %v", err)
	}
	if string(secret.Data["key1"]) != "updated" {
		t.Fatalf("expected the key to be updated, got %q", string(secret.Data["key1"]))
	}
}

func TestUpdateExistingSecretDataUnknownKey(t *testing.T) {
	client := fake.NewSimpleClientset()
	namespace := "oscar-svc"

	if _, err := client.CoreV1().Secrets(namespace).Create(t.Context(), &v1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "upd-secret", Namespace: namespace},
		Data:       map[string][]byte{"key1": []byte("value1")},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("seed secret error: %v", err)
	}

	err := UpdateExistingSecretData("upd-secret", namespace, map[string]string{"key1": "updated", "key2": "value2"}, client)
	if !errors.Is(err, ErrSecretKeyNotFound) {
		t.Fatalf("expected ErrSecretKeyNotFound, got %v", err)
	}

	secret, err := client.CoreV1().Secrets(namespace).Get(t.Context(), "upd-secret", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("failed retrieving secret after update: %v", err)
	}
	if string(secret.Data["key1"]) != "value1" {
		t.Fatalf("expected the existing key to be preserved, got %q", string(secret.Data["key1"]))
	}
	if _, found := secret.Data["key2"]; found {
		t.Fatal("expected the new key to not be stored")
	}
}

func TestDeleteSecretData(t *testing.T) {
	client := fake.NewSimpleClientset()
	namespace := "oscar-svc"

	if _, err := client.CoreV1().Secrets(namespace).Create(t.Context(), &v1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "del-secret", Namespace: namespace},
		Data:       map[string][]byte{"key1": []byte("value1"), "key2": []byte("value2")},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("seed secret error: %v", err)
	}

	if err := DeleteSecretData("del-secret", namespace, []string{"key1", "key1"}, client); err != nil {
		t.Fatalf("DeleteSecretData error: %v", err)
	}

	secret, err := client.CoreV1().Secrets(namespace).Get(t.Context(), "del-secret", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("failed retrieving secret after delete: %v", err)
	}
	if _, found := secret.Data["key1"]; found {
		t.Fatal("expected key1 to be removed")
	}
	if string(secret.Data["key2"]) != "value2" {
		t.Fatalf("expected key2 to be preserved, got %q", string(secret.Data["key2"]))
	}
}

func TestDeleteSecretDataRemovesEmptySecret(t *testing.T) {
	client := fake.NewSimpleClientset()
	namespace := "oscar-svc"

	if _, err := client.CoreV1().Secrets(namespace).Create(t.Context(), &v1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "del-secret", Namespace: namespace},
		Data:       map[string][]byte{"key1": []byte("value1")},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("seed secret error: %v", err)
	}

	if err := DeleteSecretData("del-secret", namespace, []string{"key1"}, client); err != nil {
		t.Fatalf("DeleteSecretData error: %v", err)
	}
	if SecretExists("del-secret", namespace, client, nil) {
		t.Fatal("expected the secret to be removed once it has no more keys")
	}
}

func TestDeleteSecretDataUnknownKey(t *testing.T) {
	client := fake.NewSimpleClientset()
	namespace := "oscar-svc"

	if _, err := client.CoreV1().Secrets(namespace).Create(t.Context(), &v1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "del-secret", Namespace: namespace},
		Data:       map[string][]byte{"key1": []byte("value1")},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("seed secret error: %v", err)
	}

	err := DeleteSecretData("del-secret", namespace, []string{"missing"}, client)
	if !errors.Is(err, ErrSecretKeyNotFound) {
		t.Fatalf("expected ErrSecretKeyNotFound, got %v", err)
	}

	if !SecretExists("del-secret", namespace, client, nil) {
		t.Fatal("expected the secret to be preserved when the key does not exist")
	}
}
