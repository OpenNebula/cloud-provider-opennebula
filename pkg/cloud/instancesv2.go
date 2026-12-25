/*
Copyright 2024, OpenNebula Project, OpenNebula Systems.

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

package opennebula

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	cloudprovider "k8s.io/cloud-provider"
	nodehelpers "k8s.io/cloud-provider/node/helpers"

	goca "github.com/OpenNebula/one/src/oca/go/src/goca"
	goca_vm "github.com/OpenNebula/one/src/oca/go/src/goca/schemas/vm"
)

var contextIPRegexp = regexp.MustCompile(`^ETH(\d+)_IP$`)

type InstancesV2 struct {
	Disabled bool
	ctrl     *goca.Controller
}

func NewInstancesV2(cfg OpenNebulaConfig) (*InstancesV2, error) {
	ctrl := goca.NewController(goca.NewDefaultClient(goca.OneConfig{
		Endpoint: cfg.Endpoint.ONE_XMLRPC,
		Token:    cfg.Endpoint.ONE_AUTH,
	}))
	return &InstancesV2{
		Disabled: false,
		ctrl:     ctrl,
	}, nil
}

func (i2 *InstancesV2) InstanceExists(ctx context.Context, node *corev1.Node) (bool, error) {
	if i2.Disabled {
		return false, fmt.Errorf("InstancesV2 disabled")
	}
	vm, err := i2.byUUID(ctx, node.Status.NodeInfo.SystemUUID)
	if err != nil {
		return false, err
	}
	return vm != nil, nil
}

func (i2 *InstancesV2) InstanceShutdown(ctx context.Context, node *corev1.Node) (bool, error) {
	if i2.Disabled {
		return false, fmt.Errorf("InstancesV2 disabled")
	}
	vm, err := i2.byUUID(ctx, node.Status.NodeInfo.SystemUUID)
	if err != nil {
		return false, err
	}
	if vm == nil {
		return false, fmt.Errorf("instance not found")
	}

	state, _, err := vm.State()
	if err != nil {
		return false, err
	}

	switch state {
	case goca_vm.Poweroff, goca_vm.Undeployed:
		return true, nil
	default:
		return false, nil
	}
}

func (i2 *InstancesV2) InstanceMetadata(ctx context.Context, node *corev1.Node) (*cloudprovider.InstanceMetadata, error) {
	if i2.Disabled {
		return nil, fmt.Errorf("InstancesV2 disabled")
	}
	vm, err := i2.byUUID(ctx, node.Status.NodeInfo.SystemUUID)
	if err != nil {
		return nil, err
	}
	if vm == nil {
		return nil, fmt.Errorf("instance not found")
	}

	addresses, err := contextIPs(vm)
	if err != nil {
		return nil, err
	}

	// The API server rejects duplicate node addresses, AddToNodeAddresses skips them.
	nodeAddresses := []corev1.NodeAddress{}
	for _, address4 := range addresses {
		nodehelpers.AddToNodeAddresses(&nodeAddresses,
			corev1.NodeAddress{
				Type:    corev1.NodeInternalIP,
				Address: address4,
			},
			corev1.NodeAddress{
				Type:    corev1.NodeExternalIP,
				Address: address4,
			},
		)
	}

	return &cloudprovider.InstanceMetadata{
		ProviderID:    fmt.Sprintf("one://%d", vm.ID),
		NodeAddresses: nodeAddresses,
		InstanceType:  "",
		Zone:          "",
		Region:        "",
	}, nil
}

// contextIPs returns the IPv4 address of every NIC in the VM context (ETH0_IP,
// ETH1_IP, ...), ordered by NIC number. OpenNebula leaves ETHx_IP empty for a NIC
// without IPv4, so the result can be empty.
func contextIPs(vm *goca_vm.VM) ([]string, error) {
	contextVec, err := vm.Template.GetVector("CONTEXT")
	if err != nil {
		return nil, err
	}

	found := false
	byNIC := map[int]string{}
	for _, pair := range contextVec.Pairs {
		match := contextIPRegexp.FindStringSubmatch(pair.Key())
		if match == nil {
			continue
		}
		found = true
		if pair.Value == "" {
			continue
		}
		nic, err := strconv.Atoi(match[1])
		if err != nil {
			return nil, err
		}
		byNIC[nic] = pair.Value
	}
	if !found {
		return nil, fmt.Errorf("no ETHx_IP found in the context of VM %d", vm.ID)
	}

	nics := make([]int, 0, len(byNIC))
	for nic := range byNIC {
		nics = append(nics, nic)
	}
	slices.Sort(nics)

	ips := make([]string, 0, len(nics))
	for _, nic := range nics {
		ips = append(ips, byNIC[nic])
	}
	return ips, nil
}

func (i2 *InstancesV2) byUUID(ctx context.Context, vmUUID string) (*goca_vm.VM, error) {
	pool, err := i2.ctrl.VMs().InfoExtendedContext(ctx, -2)
	if err != nil {
		return nil, err
	}
	for _, vm := range pool.VMs {
		osUUID, err := vm.Template.GetStrFromVec("OS", "UUID")
		if err != nil {
			return nil, err
		}
		if vmUUID == osUUID {
			return &vm, nil
		}
	}
	return nil, nil
}
