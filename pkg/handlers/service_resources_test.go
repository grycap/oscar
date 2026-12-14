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
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/grycap/oscar/v4/pkg/types"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	testclient "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func newResourceNode(t *testing.T, name, cpu, memory string) *corev1.Node {
	t.Helper()
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Status: corev1.NodeStatus{
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse(cpu),
				corev1.ResourceMemory: resource.MustParse(memory),
			},
		},
	}
}

func TestCheckServiceResources(t *testing.T) {
	totalCPU := resource.MustParse("4")
	totalMemory := resource.MustParse("8Gi")

	tests := []struct {
		name       string
		service    types.Service
		wantStatus int
	}{
		{"within limits", types.Service{CPU: "1", Memory: "1Gi"}, 0},
		{"equal to limits", types.Service{CPU: "4", Memory: "8Gi"}, 0},
		{"cpu exceeds cluster", types.Service{CPU: "5", Memory: "1Gi"}, http.StatusUnprocessableEntity},
		{"memory exceeds cluster", types.Service{CPU: "1", Memory: "16Gi"}, http.StatusInsufficientStorage},
		{"both exceed prefers cpu", types.Service{CPU: "5", Memory: "16Gi"}, http.StatusUnprocessableEntity},
		{"unparseable values ignored", types.Service{CPU: "lots", Memory: "much"}, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, msg := checkServiceResources(&tt.service, totalCPU, totalMemory)
			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d", status, tt.wantStatus)
			}
			if tt.wantStatus != 0 && msg == "" {
				t.Fatal("expected a non-empty message for a rejected request")
			}
		})
	}
}

func TestCheckServiceClusterResources(t *testing.T) {
	tests := []struct {
		name       string
		nodes      []runtime.Object
		service    types.Service
		wantStatus int
	}{
		{
			"cpu rejected",
			[]runtime.Object{newResourceNode(t, "node1", "4", "8Gi")},
			types.Service{Name: "svc", CPU: "8", Memory: "1Gi"},
			http.StatusUnprocessableEntity,
		},
		{
			"memory rejected",
			[]runtime.Object{newResourceNode(t, "node1", "4", "8Gi")},
			types.Service{Name: "svc", CPU: "1", Memory: "16Gi"},
			http.StatusInsufficientStorage,
		},
		{
			"request matching cluster total allowed",
			[]runtime.Object{newResourceNode(t, "node1", "4", "8Gi")},
			types.Service{Name: "svc", CPU: "4", Memory: "8Gi"},
			0,
		},
		{
			"totals summed across nodes",
			[]runtime.Object{
				newResourceNode(t, "node1", "2", "4Gi"),
				newResourceNode(t, "node2", "2", "4Gi"),
			},
			types.Service{Name: "svc", CPU: "3", Memory: "8Gi"},
			0,
		},
		{
			"empty cluster passes through",
			[]runtime.Object{},
			types.Service{Name: "svc", CPU: "1000", Memory: "1000Gi"},
			0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := testclient.NewSimpleClientset(tt.nodes...)
			status, msg := checkServiceClusterResources(context.Background(), client, &tt.service)
			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d", status, tt.wantStatus)
			}
			if tt.wantStatus != 0 && msg == "" {
				t.Fatal("expected a non-empty message for a rejected request")
			}
			if tt.wantStatus == http.StatusUnprocessableEntity && !strings.Contains(msg, "CPU") {
				t.Errorf("cpu rejection message should mention CPU, got %q", msg)
			}
			if tt.wantStatus == http.StatusInsufficientStorage && !strings.Contains(msg, "memory") {
				t.Errorf("memory rejection message should mention memory, got %q", msg)
			}
		})
	}
}

func TestCheckServiceClusterResourcesListError(t *testing.T) {
	client := testclient.NewSimpleClientset()
	client.PrependReactor("list", "nodes", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("cannot list nodes")
	})

	status, msg := checkServiceClusterResources(context.Background(), client, &types.Service{Name: "svc", CPU: "1000", Memory: "1000Gi"})
	if status != 0 {
		t.Fatalf("status = %d, want 0 when nodes cannot be listed", status)
	}
	if msg != "" {
		t.Fatalf("unexpected message %q", msg)
	}
}
