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

	"github.com/grycap/oscar/v4/pkg/types"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// checkServiceClusterResources compares the service requested CPU and memory
// against the total allocatable resources of the cluster. It returns the HTTP
// status code and the message to be reported back to the client when the
// cluster could never satisfy the request: http.StatusUnprocessableEntity for
// CPU and http.StatusInsufficientStorage for RAM. When both resources are
// insufficient the CPU error takes precedence. When the request can be
// satisfied or the totals cannot be determined (for example, listing the
// nodes fails), it returns 0 and an empty message so the request continues.
func checkServiceClusterResources(ctx context.Context, kubeClientset kubernetes.Interface, service *types.Service) (int, string) {
	totalCPU, totalMemory, nodeCount, err := sumClusterAllocatable(ctx, kubeClientset)
	if err != nil {
		log.Printf("warning: unable to check cluster resources for service '%s': %v", service.Name, err)
		return 0, ""
	}
	if nodeCount == 0 {
		return 0, ""
	}
	return checkServiceResources(service, totalCPU, totalMemory)
}

// checkServiceResources compares the service requested CPU and memory against
// the given cluster resource totals and returns the HTTP status code and
// message for the client when the requested amounts exceed those totals.
func checkServiceResources(service *types.Service, totalCPU, totalMemory resource.Quantity) (int, string) {
	if cpu, err := resource.ParseQuantity(service.CPU); err == nil && cpu.Cmp(totalCPU) > 0 {
		return http.StatusUnprocessableEntity, fmt.Sprintf("insufficient cluster CPU: the service requires %s but the cluster provides at most %s", service.CPU, totalCPU.String())
	}
	if memory, err := resource.ParseQuantity(service.Memory); err == nil && memory.Cmp(totalMemory) > 0 {
		return http.StatusInsufficientStorage, fmt.Sprintf("insufficient cluster memory: the service requires %s but the cluster provides at most %s", service.Memory, totalMemory.String())
	}
	return 0, ""
}

// sumClusterAllocatable returns the sum of the allocatable CPU and memory of
// all the cluster nodes. The returned count is the number of nodes found, so
// zero means an empty cluster.
func sumClusterAllocatable(ctx context.Context, kubeClientset kubernetes.Interface) (resource.Quantity, resource.Quantity, int, error) {
	nodes, err := kubeClientset.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return resource.Quantity{}, resource.Quantity{}, 0, err
	}
	var totalCPU, totalMemory resource.Quantity
	for _, node := range nodes.Items {
		if quantity, ok := node.Status.Allocatable[corev1.ResourceCPU]; ok {
			totalCPU.Add(quantity)
		}
		if quantity, ok := node.Status.Allocatable[corev1.ResourceMemory]; ok {
			totalMemory.Add(quantity)
		}
	}
	return totalCPU, totalMemory, len(nodes.Items), nil
}
