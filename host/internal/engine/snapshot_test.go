package engine

import (
	"testing"
)

func fixture(service, component, id string) Container {
	c := Container{ID: id}
	c.Config.Image = "fixed-release-image"
	c.Config.Labels = map[string]string{"com.docker.compose.project": "nelvi-example", "com.docker.compose.service": service,
		"org.nelvi.instance": "example", "org.nelvi.managed": "true", "org.nelvi.component": component}
	c.State.Running = true
	c.Mounts = []Mount{{Type: "volume", Name: "nelvi-data", Destination: "/data", RW: true}}
	return c
}
func TestSnapshotPinsExactDockerAndVolumes(t *testing.T) {
	a, b := fixture("nelvi-core", "core", "aaaaaaaaaaaa"), fixture("nelvi-frontend", "frontend", "bbbbbbbbbbbb")
	owner := Ownership{Verified: true, ReadOnly: true, Instance: "example", DaemonID: "daemon-1", Project: "nelvi-example", Observed: []Service{{Name: "core", ID: a.ID, Running: true}, {Name: "frontend", ID: b.ID, Running: true}}}
	before, err := BuildSnapshot(owner, []Container{b, a})
	if err != nil {
		t.Fatal(err)
	}
	b.State.Running = false
	after, err := BuildSnapshot(owner, []Container{a, b})
	if err == nil {
		t.Fatal("modified running state should fail owner attestation", after)
	}
	owner.Observed[1].Running = false
	after, err = BuildSnapshot(owner, []Container{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if err := before.SameIdentities(after); err != nil {
		t.Fatal(err)
	}
	after.Containers[0].Mounts[0].Name = "other-volume"
	if before.SameIdentities(after) == nil {
		t.Fatal("volume substitution accepted")
	}
	for _, modify := range []func(*Container){
		func(v *Container) { delete(v.Config.Labels, "org.nelvi.instance") },
		func(v *Container) { v.Config.Labels["org.nelvi.managed"] = "false" },
		func(v *Container) { v.Mounts[0].Name = "" },
	} {
		copy := fixture("nelvi-core", "core", a.ID)
		modify(&copy)
		if _, err := BuildSnapshot(owner, []Container{copy, b}); err == nil {
			t.Fatal("invalid inventory accepted")
		}
	}
	if _, err := BuildSnapshot(owner, []Container{a, a, b}); err == nil {
		t.Fatal("duplicate service accepted")
	}
}

func TestSnapshotRecognizesOnlyTheTwoUnlabeledLegacyServices(t *testing.T) {
	core := fixture("nelvi-core", "core", "aaaaaaaaaaaa")
	frontend := fixture("nelvi-frontend", "frontend", "bbbbbbbbbbbb")
	owner := Ownership{Verified: true, ReadOnly: true, Instance: "example", DaemonID: "daemon-1", Project: "nelvi-example",
		Observed: []Service{{Name: "core", ID: core.ID, Running: true}, {Name: "frontend", ID: frontend.ID, Running: true}}}
	for _, service := range []string{"object-store-init", "nelvi-docker-read-proxy"} {
		component := service
		if service == "nelvi-docker-read-proxy" {
			component = "docker-read-proxy"
		}
		legacy := fixture(service, component, "cccccccccccc")
		legacy.Name = "/nelvi-example-" + service + "-1"
		delete(legacy.Config.Labels, "org.nelvi.instance")
		delete(legacy.Config.Labels, "org.nelvi.managed")
		if _, err := BuildSnapshot(owner, []Container{core, frontend, legacy}); err != nil {
			t.Fatalf("valid unlabeled legacy service %s rejected: %v", service, err)
		}
		for _, bad := range []struct {
			name string
			edit func(*Container)
		}{
			{"foreign name", func(c *Container) { c.Name = "/some-other-project-" + service + "-1" }},
			{"conflicting instance", func(c *Container) { c.Config.Labels["org.nelvi.instance"] = "other" }},
			{"conflicting managed", func(c *Container) { c.Config.Labels["org.nelvi.managed"] = "false" }},
			{"conflicting component", func(c *Container) { c.Config.Labels["org.nelvi.component"] = "foreign" }},
			{"foreign compose project", func(c *Container) { c.Config.Labels["com.docker.compose.project"] = "foreign" }},
		} {
			c := legacy
			c.Config.Labels = make(map[string]string, len(legacy.Config.Labels))
			for key, value := range legacy.Config.Labels {
				c.Config.Labels[key] = value
			}
			bad.edit(&c)
			if _, err := BuildSnapshot(owner, []Container{core, frontend, c}); err == nil {
				t.Fatalf("%s accepted for %s", bad.name, service)
			}
		}
	}
	other := fixture("arbitrary-service", "other", "cccccccccccc")
	other.Name = "/nelvi-example-arbitrary-service-1"
	delete(other.Config.Labels, "org.nelvi.instance")
	delete(other.Config.Labels, "org.nelvi.managed")
	if _, err := BuildSnapshot(owner, []Container{core, frontend, other}); err == nil {
		t.Fatal("arbitrary unlabeled service accepted")
	}
}
