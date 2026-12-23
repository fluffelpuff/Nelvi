package main

import (
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

func main() {
	instance := strings.TrimSpace(os.Getenv("NELVI_INSTANCE_ID"))
	if instance == "" {
		log.Fatal("NELVI_INSTANCE_ID is required")
	}
	addr := os.Getenv("NELVI_DOCKER_PROXY_ADDR")
	if addr == "" {
		addr = ":2375"
	}
	sock := os.Getenv("NELVI_DOCKER_SOCKET")
	if sock == "" {
		sock = "/var/run/docker.sock"
	}
	server := &http.Server{Addr: addr, Handler: newDockerReadProxy(sock, instance), ReadHeaderTimeout: 4 * time.Second, IdleTimeout: 15 * time.Second, MaxHeaderBytes: 8192}
	log.Printf("Docker read-only telemetry proxy listening on %s for instance %s", addr, instance)
	log.Fatal(server.ListenAndServe())
}
