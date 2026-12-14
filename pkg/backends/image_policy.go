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
	"fmt"
	"log"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
)

// dockerHubRegistry is the canonical registry name for Docker Hub. Both
// entry parsing and FDL image reference canonicalization resolve Docker Hub
// to this name, so allowlist entries and image fields can be compared.
const dockerHubRegistry = "index.docker.io"

// allowedRepository is an allowlist entry normalized to a registry and the
// repository path (namespace prefix) that FDL image references are matched
// against.
type allowedRepository struct {
	registry   string
	repository string
}

// parseAllowedRepositories parses an image repository allowlist. Entries that
// cannot be normalized are logged and skipped so that a malformed entry does
// not disable the restriction.
func parseAllowedRepositories(allowed []string, policy string) []allowedRepository {
	repositories := make([]allowedRepository, 0, len(allowed))
	for _, entry := range allowed {
		repository, err := normalizeRepositoryEntry(entry)
		if err != nil {
			log.Printf("WARNING: skipping malformed allowed image repository %q in %s: %v", entry, policy, err)
			continue
		}
		repositories = append(repositories, repository)
	}
	return repositories
}

// ValidateAllowedImageRepositories checks that every entry can be normalized
// to a Docker image repository path. It returns one error message per
// malformed entry; an empty result means the list is valid.
func ValidateAllowedImageRepositories(allowed []string) []string {
	invalid := make([]string, 0)
	for _, entry := range allowed {
		if _, err := normalizeRepositoryEntry(entry); err != nil {
			invalid = append(invalid, fmt.Sprintf("invalid allowed image repository %q: %v", entry, err))
		}
	}
	return invalid
}

// normalizeRepositoryEntry normalizes one allowed_image_repositories entry
// into a canonical (registry, repository path) pair.
//
// Surrounding whitespace and trailing slashes are ignored. Tags and digests
// carried by the entry are dropped so that an entry names a repository path
// rather than one concrete image (for example,
// "linuxserver/code-server:4.146.0" means the repository
// "linuxserver/code-server").
//
// Entries with an explicit registry keep the remaining path as-is, so
// "docker.io/ai4oshub" matches images "ai4oshub/app:tag" and
// "docker.io/ai4oshub/app:tag" without the implicit Docker Hub library
// repository being injected. Unqualified entries default to Docker Hub and
// follow Docker Hub image naming: "ubuntu" becomes "library/ubuntu", while
// "linuxserver/code-server" stays "linuxserver/code-server".
func normalizeRepositoryEntry(entry string) (allowedRepository, error) {
	entry = strings.TrimSpace(entry)
	entry = strings.TrimSuffix(entry, "/")
	if entry == "" {
		return allowedRepository{}, fmt.Errorf("entry must not be empty")
	}
	entry = stripTagOrDigest(entry)

	first, rest, hasSlash := strings.Cut(entry, "/")
	registry := ""
	repository := entry
	if hasSlash && looksLikeRegistry(first) {
		registry, repository = first, rest
	}
	// docker.io is the Docker Hub alias; unqualified entries and aliases
	// are canonicalized to its canonical name.
	if registry == "" || registry == "docker.io" {
		registry = dockerHubRegistry
	}
	if repository == "" {
		return allowedRepository{}, fmt.Errorf("must include a repository path after the registry")
	}
	if registry == dockerHubRegistry && !hasSlash && !strings.Contains(repository, "/") {
		// Unqualified single-segment names are Docker Hub library images.
		repository = "library/" + repository
	}
	if _, err := name.NewRepository(registry + "/" + repository); err != nil {
		// Final syntactic sanity check over the normalized path.
		return allowedRepository{}, fmt.Errorf("%v", err)
	}
	return allowedRepository{registry: registry, repository: repository}, nil
}

// looksLikeRegistry reports whether a leading path segment can be a registry
// host: it contains a dot or a port colon, or is "localhost". This mirrors
// the registry detection used by Docker image reference parsing.
func looksLikeRegistry(segment string) bool {
	if segment == "localhost" {
		return true
	}
	return strings.ContainsAny(segment, ".:")
}

// stripTagOrDigest removes a tag or digest suffix from the last path
// segment of an entry, since allowlist entries name a repository path and
// may still carry a tag (for example, "code-server:4.146.0").
func stripTagOrDigest(entry string) string {
	sep := strings.LastIndexByte(entry, '/')
	last := entry
	if sep >= 0 {
		last = entry[sep+1:]
	}
	for _, cut := range []byte{':', '@'} {
		if i := strings.IndexByte(last, cut); i > 0 {
			last = last[:i]
			break
		}
	}
	if sep < 0 {
		return last
	}
	return entry[:sep+1] + last
}
