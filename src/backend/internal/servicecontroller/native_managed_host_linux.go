//go:build linux

package servicecontroller

import "nelvi/internal/networkgateway"

// v1 and the P6 gateway share the exact same guard loader and generation checks.
const managedEgressDir = networkgateway.ManagedEgressDir

var readManagedEgressState = networkgateway.ReadManagedEgressState
var parseManagedEgressState = networkgateway.ParseManagedEgressState
var loadManagedEgressAt = networkgateway.LoadManagedEgressAt
var loadManagedEgress = networkgateway.LoadManagedEgress
