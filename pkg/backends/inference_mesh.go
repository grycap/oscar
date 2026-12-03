package backends

import (
	"log"
	"time"

	"github.com/grycap/oscar/v4/pkg/types"
)

// StartInferenceMeshReconciler repairs opted-in resources and removes routers
// when the operator disables the feature and restarts the manager.
func StartInferenceMeshReconciler(back types.ServerlessBackend, cfg *types.Config) {
	for {
		services, err := back.ListServices()
		failed := err != nil
		if err != nil {
			log.Printf("inference mesh: listing services: %v", err)
		}
		for _, service := range services {
			if !service.HasInferenceMesh() {
				continue
			}
			// Read current state again instead of acting on an old list snapshot.
			current, err := back.ReadService(service.Namespace, service.Name)
			if err != nil {
				continue
			}
			if err := types.ReconcileInferenceMesh(current, cfg); err != nil {
				failed = true
				log.Printf("inference mesh %s/%s: %v", service.Namespace, service.Name, err)
			}
		}
		// With the flag off, only the startup cleanup is necessary. New opt-ins
		// are rejected until the operator changes the flag and restarts.
		if !cfg.InferenceMeshEnable && !failed {
			return
		}
		time.Sleep(15 * time.Second)
	}
}
