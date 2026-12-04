package ui

import "github.com/ironpark/gvx-desktop/internal/sandbox"

// dindSandbox is a sandbox of the user's own that runs docker:dind: what
// the Docker Engine recipe's sandbox became when the recipe was retired.
func dindSandbox() sandbox.Spec {
	return sandbox.Spec{
		ID: "dind", Name: "docker-engine", Image: "docker:dind", Command: "--tls=false",
		Env: []string{"DOCKER_TLS_CERTDIR="}, Memory: "2g",
		Ports:  []string{"127.0.0.1:9000-9019:9000-9019"},
		Mounts: []sandbox.Mount{{Type: sandbox.MountVolume, Source: "gvx-docker", Target: "/var/lib/docker"}},
	}
}
