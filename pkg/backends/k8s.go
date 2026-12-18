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

package backends

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/grycap/oscar/v4/pkg/backends/resources"
	"github.com/grycap/oscar/v4/pkg/imagepuller"
	"github.com/grycap/oscar/v4/pkg/types"
	"github.com/grycap/oscar/v4/pkg/utils"
	appsv1 "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	serving "knative.dev/serving/pkg/apis/serving"
)

const ConfigMapNameOSCAR = "additional-oscar-config"

// KubeBackend struct to represent a Kubernetes client to store services as podTemplates
type KubeBackend struct {
	kubeClientset kubernetes.Interface
	config        *types.Config
}

// MakeKubeBackend makes a KubeBackend with the provided k8s clientset
func MakeKubeBackend(kubeClientset kubernetes.Interface, cfg *types.Config) *KubeBackend {
	return &KubeBackend{
		kubeClientset: kubeClientset,
		config:        cfg,
	}
}

// GetInfo returns the ServerlessBackendInfo with the name and version
func (k *KubeBackend) GetInfo() *types.ServerlessBackendInfo {
	// As this ServerlessBackend stores the Services in k8s, the BackendInfo is not needed
	// because types.Info already shows the kubernetes version of the system
	return nil
}

// ListServices returns a slice with all services registered in the provided namespace
func (k *KubeBackend) ListServices(namespaces ...string) ([]*types.Service, error) {
	// Get the list with all OSCAR services
	configmaps, err := getAllServicesConfigMaps(k.kubeClientset, namespaces...)
	if err != nil {
		log.Printf("WARNING: %v\n", err)
		return nil, err
	}
	services := []*types.Service{}

	for _, cm := range configmaps.Items {
		service, err := getServiceFromConfigMap(&cm) // #nosec G601
		if err != nil {
			return nil, err
		}
		service.Namespace = cm.Namespace
		services = append(services, service)
	}
	return services, nil
}

// ListServicesByName returns a slice with services matching the provided name in the provided namespace(s)
func (k *KubeBackend) ListServicesByName(name string, namespaces ...string) ([]*types.Service, error) {
	// Get the list with all OSCAR services in the specified namespace(s)
	configmaps, err := getAllServicesConfigMaps(k.kubeClientset, namespaces...)
	if err != nil {
		log.Printf("WARNING: %v\n", err)
		return nil, err
	}
	services := []*types.Service{}

	// Filter configmaps by service name
	for _, cm := range configmaps.Items {
		if cm.Labels[types.ServiceLabel] == name {
			service, err := getServiceFromConfigMap(&cm) // #nosec G601
			if err != nil {
				return nil, err
			}
			service.Namespace = cm.Namespace
			services = append(services, service)
		}
	}
	return services, nil
}

// CreateService creates a new service as a k8s podTemplate
func (k *KubeBackend) CreateService(service types.Service) error {
	namespace := service.Namespace
	if namespace == "" {
		namespace = k.config.ServicesNamespace
	}

	// Check if there is some user defined settings for OSCAR
	err := checkAdditionalConfig(ConfigMapNameOSCAR, k.config.ServicesNamespace, service, k.config, k.kubeClientset)
	if err != nil {
		return err
	}

	// Create the configMap with FDL and user-script
	err = createServiceConfigMap(&service, namespace, k.kubeClientset)
	if err != nil {
		return err
	}

	if err := resources.EnsureServiceVolume(context.TODO(), k.config, k.kubeClientset, service, namespace); err != nil {
		if delErr := deleteServiceConfigMap(service.Name, namespace, k.kubeClientset); delErr != nil {
			log.Println(delErr.Error())
		}
		if delErr := resources.DeleteServiceVolume(context.TODO(), k.kubeClientset, service, namespace); delErr != nil {
			log.Println(delErr.Error())
		}
		return err
	}

	// Create podSpec from the service
	podSpec, err := service.ToPodSpec(k.config)
	if err != nil {
		// Delete the previously created configMap
		if delErr := deleteServiceConfigMap(service.Name, namespace, k.kubeClientset); delErr != nil {
			log.Println(delErr.Error())
		}
		if delErr := resources.DeleteServiceVolume(context.TODO(), k.kubeClientset, service, namespace); delErr != nil {
			log.Println(delErr.Error())
		}
		return err
	}

	// Create the podTemplate spec
	podTemplate := &v1.PodTemplate{
		ObjectMeta: metav1.ObjectMeta{
			Name:        service.Name,
			Namespace:   namespace,
			Labels:      service.Labels,
			Annotations: service.Annotations,
		},
		Template: v1.PodTemplateSpec{
			Spec: *podSpec,
		},
	}
	_, err = k.kubeClientset.CoreV1().PodTemplates(namespace).Create(context.TODO(), podTemplate, metav1.CreateOptions{})
	if err != nil {
		// Delete the previously created configMap
		if delErr := deleteServiceConfigMap(service.Name, namespace, k.kubeClientset); delErr != nil {
			log.Println(delErr.Error())
		}
		if delErr := resources.DeleteServiceVolume(context.TODO(), k.kubeClientset, service, namespace); delErr != nil {
			log.Println(delErr.Error())
		}
		return err
	}

	//Create an expose service
	if len(service.Expose.APIPort) > 0 && service.Expose.APIPort[0] != 0 {
		err = resources.CreateExpose(&service, namespace, k.kubeClientset, k.config)
		if err != nil {
			return err
		}
	}
	//Create deaemonset to cache the service image on all the nodes
	if service.ImagePrefetch {
		err = imagepuller.CreateDaemonset(k.config, service, namespace, k.kubeClientset)
		if err != nil {
			return err
		}
	}

	return nil
}

// ReadService returns a Service
func (k *KubeBackend) ReadService(namespace, name string) (*types.Service, error) {
	serviceNamespace := namespace
	var err error
	if serviceNamespace == "" {
		serviceNamespace, err = k.resolveServiceNamespace(name)
		if err != nil {
			return nil, err
		}
	}

	// Check if service exists
	if _, err := k.kubeClientset.CoreV1().PodTemplates(serviceNamespace).Get(context.TODO(), name, metav1.GetOptions{}); err != nil {
		return nil, err
	}

	// Get the configMap of the Service
	cm, err := k.kubeClientset.CoreV1().ConfigMaps(serviceNamespace).Get(context.TODO(), name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("the service \"%s\" does not have a registered ConfigMap", name)
	}

	// Get service from configMap's FDL
	svc, err := getServiceFromConfigMap(cm)
	if err != nil {
		return nil, err
	}

	svc.Namespace = serviceNamespace

	return svc, nil
}

// UpdateService updates an existent service
func (k *KubeBackend) UpdateService(service types.Service) error {
	namespace := service.Namespace
	if namespace == "" {
		namespace = k.config.ServicesNamespace
	}

	// Check if there is some user defined settings for OSCAR
	if err := checkAdditionalConfig(ConfigMapNameOSCAR, k.config.ServicesNamespace, service, k.config, k.kubeClientset); err != nil {
		return err
	}

	// Get the old service's configMap
	oldCm, err := k.kubeClientset.CoreV1().ConfigMaps(namespace).Get(context.TODO(), service.Name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("the service \"%s\" does not have a registered ConfigMap", service.Name)
	}

	// Update the configMap with FDL and user-script
	if err := updateServiceConfigMap(&service, namespace, k.kubeClientset); err != nil {
		return err
	}

	// Create podSpec from the service
	podSpec, err := service.ToPodSpec(k.config)
	if err != nil {
		// Restore the old configMap
		_, resErr := k.kubeClientset.CoreV1().ConfigMaps(namespace).Update(context.TODO(), oldCm, metav1.UpdateOptions{})
		if resErr != nil {
			log.Println(resErr.Error())
		}
		return err
	}

	// Create the podTemplate spec
	podTemplate := &v1.PodTemplate{
		ObjectMeta: metav1.ObjectMeta{
			Name:      service.Name,
			Namespace: namespace,
			Labels: map[string]string{
				types.ServiceLabel: service.Name,
			},
		},
		Template: v1.PodTemplateSpec{
			Spec: *podSpec,
		},
	}
	_, err = k.kubeClientset.CoreV1().PodTemplates(namespace).Update(context.TODO(), podTemplate, metav1.UpdateOptions{})
	if err != nil {
		// Restore the old configMap
		_, resErr := k.kubeClientset.CoreV1().ConfigMaps(namespace).Update(context.TODO(), oldCm, metav1.UpdateOptions{})
		if resErr != nil {
			log.Println(resErr.Error())
		}
		return err
	}

	// If the service is exposed update its configuration
	if len(service.Expose.APIPort) > 0 && service.Expose.APIPort[0] != 0 {
		err = resources.UpdateExpose(service, namespace, k.kubeClientset, k.config)
		if err != nil {
			return err
		}
		err = updateServiceConfigMap(&service, namespace, k.kubeClientset)
		if err != nil {
			log.Printf("Warning: failed to update ConfigMap with runtime NodePorts: %v\n", err)
		}
	}

	//Create deaemonset to cache the service image on all the nodes
	if service.ImagePrefetch {
		err = imagepuller.CreateDaemonset(k.config, service, namespace, k.kubeClientset)
		if err != nil {
			return err
		}
	}

	return nil
}

// DeleteService deletes a service
func (k *KubeBackend) DeleteService(service types.Service) error {
	name := service.Name
	namespace := service.Namespace
	if namespace == "" {
		namespace = k.config.ServicesNamespace
	}
	if err := k.kubeClientset.CoreV1().PodTemplates(namespace).Delete(context.TODO(), name, metav1.DeleteOptions{}); err != nil {
		return err
	}

	// Delete the service's configMap
	if delErr := deleteServiceConfigMap(name, namespace, k.kubeClientset); delErr != nil {
		log.Println(delErr.Error())
	}

	// Delete all the service's jobs
	if err := deleteServiceJobs(name, namespace, k.kubeClientset); err != nil {
		log.Printf("Error deleting associated jobs for service \"%s\": %v\n", name, err)
	}

	if err := resources.DeleteServiceVolume(context.TODO(), k.kubeClientset, service, namespace); err != nil {
		log.Printf("Error deleting managed volume for service \"%s\": %v\n", name, err)
	}

	if utils.SecretExists(name, namespace, k.kubeClientset, nil) {
		secretsErr := utils.DeleteSecret(name, namespace, k.kubeClientset)
		if secretsErr != nil {
			log.Printf("Error deleting asociated secret: %v", secretsErr)
		}
	}

	// If service is exposed delete the exposed k8s components
	if len(service.Expose.APIPort) > 0 && service.Expose.APIPort[0] != 0 {
		if err := resources.DeleteExpose(name, namespace, k.kubeClientset, k.config); err != nil {
			return fmt.Errorf("error deleting all associated kubernetes components of exposed service \"%s\": %v", name, err)
		}
	}

	return nil
}

func (k *KubeBackend) resolveServiceNamespace(name string) (string, error) {
	listOpts := metav1.ListOptions{
		LabelSelector: fmt.Sprintf("%s=%s", types.ServiceLabel, name),
	}
	configmaps, err := k.kubeClientset.CoreV1().ConfigMaps("").List(context.TODO(), listOpts)
	if err != nil {
		return "", err
	}

	if len(configmaps.Items) == 0 {
		return "", apierrors.NewNotFound(v1.Resource("configmap"), name)
	}

	if len(configmaps.Items) > 1 {
		return "", fmt.Errorf("service \"%s\" found in multiple namespaces", name)
	}

	return configmaps.Items[0].Namespace, nil
}

func getServiceFromConfigMap(cm *v1.ConfigMap) (*types.Service, error) {
	service := &types.Service{}

	// Unmarshal the FDL stored in the configMap
	if err := yaml.Unmarshal([]byte(cm.Data[types.FDLFileName]), service); err != nil {
		return nil, fmt.Errorf("the FDL of the service \"%s\" cannot be read", cm.Name)
	}

	// Add the script to the service from configmap's script value
	service.Script = cm.Data[types.ScriptFileName]

	return service, nil
}

func GetExposedServiceDeployment(kubeClientset kubernetes.Interface, namespace, serviceName string) (*appsv1.Deployment, error) {
	return kubeClientset.AppsV1().Deployments(namespace).Get(context.TODO(), resources.GetDeploymentName(serviceName), metav1.GetOptions{})
}

func ListExposedServicePods(kubeClientset kubernetes.Interface, namespace, serviceName string) (*v1.PodList, error) {
	return kubeClientset.CoreV1().Pods(namespace).List(context.TODO(), metav1.ListOptions{
		LabelSelector: string(resources.KeyLabelApp) + "=" + resources.GetKeyLabelApp(serviceName),
	})
}

func GetModelServingServiceDeployment(kubeClientset kubernetes.Interface, namespace, podAndDplName string) (*appsv1.Deployment, error) {
	return kubeClientset.AppsV1().Deployments(namespace).Get(context.TODO(), podAndDplName, metav1.GetOptions{})
}

func ListModelServingServicePods(kubeClientset kubernetes.Interface, namespace, labelSelector string) (*v1.PodList, error) {
	return kubeClientset.CoreV1().Pods(namespace).List(context.TODO(), metav1.ListOptions{
		LabelSelector: labelSelector,
	})
}

func ListServicePods(kubeClientset kubernetes.Interface, namespace, serviceName string) (*v1.PodList, error) {
	return kubeClientset.CoreV1().Pods(namespace).List(context.TODO(), metav1.ListOptions{
		LabelSelector: fmt.Sprintf("%s=%s", types.ServiceLabel, serviceName),
	})
}

func ListKnativeServicePods(kubeClientset kubernetes.Interface, namespace, serviceName string) (*v1.PodList, error) {
	return kubeClientset.CoreV1().Pods(namespace).List(context.TODO(), metav1.ListOptions{
		LabelSelector: fmt.Sprintf("%s=%s", serving.ServiceLabelKey, serviceName),
	})
}

func checkAdditionalConfig(configName string, configNamespace string, service types.Service, cfg *types.Config, kubeClientset kubernetes.Interface) error {
	cm, err := GetOSCARCMConfiguration(kubeClientset, cfg.AdditionalConfigPath, cfg.Namespace)
	if apierrors.IsNotFound(err) {
		return nil // No additional configuration: images are unrestricted.
	}
	if err != nil {
		return fmt.Errorf("cannot read image repository policy: %w", err)
	}

	var allowed []string
	if err := json.Unmarshal([]byte(cm.Data[types.AIR]), &allowed); err != nil || allowed == nil {
		return fmt.Errorf("invalid image repository policy in %q", cfg.AdditionalConfigPath)
	}
	if len(allowed) == 0 {
		return nil // An empty allowlist explicitly disables the restriction.
	}

	repositories := parseAllowedRepositories(allowed, cfg.AdditionalConfigPath)
	if len(repositories) == 0 {
		// The allowlist has no valid entry; do not block service creation.
		log.Printf("WARNING: image repository policy in %q has no valid entries; image restriction disabled", cfg.AdditionalConfigPath)
		return nil
	}

	imagesToCheck := []string{service.Image}
	if service.IsModelServing() {
		imagesToCheck = service.ModelServing.GetModelSources()
	}

	for _, imageToCheck := range imagesToCheck {
		if strings.HasPrefix(imageToCheck, "oci://") {
			imageToCheck = strings.TrimPrefix(imageToCheck, "oci://")
		} else if strings.Contains(imageToCheck, "://") {
			return fmt.Errorf("invalid image reference %q: %w", imageToCheck, fmt.Errorf("only OCI image references are supported for image repository policy"))
		}

		image, err := name.ParseReference(imageToCheck)
		if err != nil {
			return fmt.Errorf("invalid image reference %q: %w", imageToCheck, err)
		}
		imageRepo := image.Context()
		for _, allowedRepo := range repositories {
			if imageRepo.RegistryStr() == allowedRepo.registry &&
				(imageRepo.RepositoryStr() == allowedRepo.repository ||
					strings.HasPrefix(imageRepo.RepositoryStr(), allowedRepo.repository+"/")) {
				return nil
			}
		}
	}
	return fmt.Errorf("image %s is not allowed for pull on the cluster. Check the additional configuration file on '%s'", service.Image, cfg.AdditionalConfigPath)
}

func createServiceConfigMap(service *types.Service, namespace string, kubeClientset kubernetes.Interface) error {
	// Copy script from service
	script := service.Script

	// Clear script from YAML
	service.Script = ""

	// Create FDL YAML
	fdl, err := service.ToYAML()
	if err != nil {
		return err
	}

	// Create ConfigMap
	cm := &v1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      service.Name,
			Namespace: namespace,
			Labels: map[string]string{
				types.ServiceLabel: service.Name,
			},
		},
		Data: map[string]string{
			types.ScriptFileName: script,
			types.FDLFileName:    fdl,
		},
	}
	_, err = kubeClientset.CoreV1().ConfigMaps(namespace).Create(context.TODO(), cm, metav1.CreateOptions{})
	if err != nil {
		return err
	}

	return nil
}

func updateServiceConfigMap(service *types.Service, namespace string, kubeClientset kubernetes.Interface) error {
	// Copy script from service
	script := service.Script

	// Clear script from YAML
	service.Script = ""

	// Create FDL YAML
	fdl, err := service.ToYAML()
	if err != nil {
		return err
	}

	// Create ConfigMap
	cm := &v1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      service.Name,
			Namespace: namespace,
			Labels: map[string]string{
				types.ServiceLabel: service.Name,
			},
		},
		Data: map[string]string{
			types.ScriptFileName: script,
			types.FDLFileName:    fdl,
		},
	}
	_, err = kubeClientset.CoreV1().ConfigMaps(namespace).Update(context.TODO(), cm, metav1.UpdateOptions{})
	if err != nil {
		return err
	}

	return nil
}

func deleteServiceConfigMap(name string, namespace string, kubeClientset kubernetes.Interface) error {
	err := kubeClientset.CoreV1().ConfigMaps(namespace).Delete(context.TODO(), name, metav1.DeleteOptions{})
	if err != nil {
		return err
	}

	return nil
}

func getAllServicesConfigMaps(kubeClientset kubernetes.Interface, namespaces ...string) (*v1.ConfigMapList, error) {
	listOpts := metav1.ListOptions{
		LabelSelector: types.ServiceLabel,
	}
	configMapsList, err := kubeClientset.CoreV1().ConfigMaps("").List(context.TODO(), listOpts)
	if err != nil {
		return nil, err
	}

	if len(namespaces) == 0 {
		return configMapsList, nil
	}

	allowed := map[string]struct{}{}
	for _, ns := range namespaces {
		if ns != "" {
			allowed[ns] = struct{}{}
		}
	}

	filtered := &v1.ConfigMapList{}
	for _, cm := range configMapsList.Items {
		if len(allowed) > 0 {
			if _, ok := allowed[cm.Namespace]; !ok {
				continue
			}
		}
		filtered.Items = append(filtered.Items, *cm.DeepCopy()) // #nosec G601
	}

	return filtered, nil
}

func deleteServiceJobs(name string, namespace string, kubeClientset kubernetes.Interface) error {
	// ListOptions to select all the associated jobs with the specified service
	listOpts := metav1.ListOptions{
		LabelSelector: fmt.Sprintf("%s=%s", types.ServiceLabel, name),
	}

	// Create DeleteOptions and configure PropagationPolicy for deleting associated pods in background
	background := metav1.DeletePropagationBackground
	delOpts := metav1.DeleteOptions{
		PropagationPolicy: &background,
	}

	// Delete jobs
	err := kubeClientset.BatchV1().Jobs(namespace).DeleteCollection(context.TODO(), delOpts, listOpts)
	if err != nil {
		return err
	}

	return nil
}

// GetKubeClientset returns the Kubernetes Clientset
func (k *KubeBackend) GetKubeClientset() kubernetes.Interface {
	return k.kubeClientset
}
