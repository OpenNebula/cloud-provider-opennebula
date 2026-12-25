/*
Copyright 2026, OpenNebula Project, OpenNebula Systems.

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
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	corev1 "k8s.io/api/core/v1"
	nodehelpers "k8s.io/cloud-provider/node/helpers"
)

const testNodeUUID = "7f3a3d0e-0b8c-4d0e-9a51-1f0c3a4a9f11"

// newTestInstances returns an InstancesV2 backed by a fake oned that knows a
// single VM with the given CONTEXT attributes.
func newTestInstances(t *testing.T, vmContext string) *InstancesV2 {
	t.Helper()

	pool := fmt.Sprintf(`<VM_POOL><VM><ID>42</ID><NAME>node</NAME><TEMPLATE>`+
		`<CONTEXT>%s</CONTEXT><OS><UUID>%s</UUID></OS>`+
		`</TEMPLATE></VM></VM_POOL>`, vmContext, testNodeUUID)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/xml")
		fmt.Fprint(w, `<?xml version="1.0"?><methodResponse><params><param><value><array><data>`+
			`<value><boolean>1</boolean></value><value><string>`)
		_ = xml.EscapeText(w, []byte(pool))
		fmt.Fprint(w, `</string></value><value><i4>0</i4></value>`+
			`</data></array></value></param></params></methodResponse>`)
	}))
	t.Cleanup(server.Close)

	i2, err := NewInstancesV2(OpenNebulaConfig{
		Endpoint: OpenNebulaEndpoint{ONE_XMLRPC: server.URL, ONE_AUTH: "user:password"},
	})
	require.NoError(t, err)
	return i2
}

func testNode() *corev1.Node {
	node := &corev1.Node{}
	node.Status.NodeInfo.SystemUUID = testNodeUUID
	return node
}

func TestInstanceMetadataNodeAddresses(t *testing.T) {
	for name, tc := range map[string]struct {
		context string
		want    []string
	}{
		"single NIC": {
			context: `<ETH0_IP>172.20.0.10</ETH0_IP>`,
			want:    []string{"172.20.0.10"},
		},
		"NICs in numeric order": {
			context: `<ETH10_IP>10.0.10.5</ETH10_IP><ETH1_IP>10.0.1.155</ETH1_IP>` +
				`<ETH1_MAC>02:00:0a:00:01:9b</ETH1_MAC><ETH0_IP>172.20.0.10</ETH0_IP>` +
				`<ETH1_ALIAS0_IP>10.0.1.200</ETH1_ALIAS0_IP><ETH2_IP></ETH2_IP>`,
			want: []string{"172.20.0.10", "10.0.1.155", "10.0.10.5"},
		},
		"same IP on two isolated networks": {
			context: `<ETH0_IP>10.0.0.5</ETH0_IP><ETH1_IP>10.0.0.5</ETH1_IP><ETH2_IP>10.0.1.155</ETH2_IP>`,
			want:    []string{"10.0.0.5", "10.0.1.155"},
		},
		"no ETH0_IP": {
			context: `<ETH1_IP>10.0.1.155</ETH1_IP>`,
			want:    []string{"10.0.1.155"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			metadata, err := newTestInstances(t, tc.context).InstanceMetadata(context.Background(), testNode())
			require.NoError(t, err)

			byType := map[corev1.NodeAddressType][]string{}
			for _, a := range metadata.NodeAddresses {
				byType[a.Type] = append(byType[a.Type], a.Address)
			}
			require.Equal(t, tc.want, byType[corev1.NodeInternalIP])
			require.Equal(t, tc.want, byType[corev1.NodeExternalIP])
		})
	}
}

// The node controller rejects a kubelet --node-ip that InstanceMetadata does not report.
func TestInstanceMetadataMatchesSecondNICNodeIP(t *testing.T) {
	i2 := newTestInstances(t, `<ETH0_IP>172.20.0.10</ETH0_IP><ETH1_IP>10.0.1.155</ETH1_IP>`)
	metadata, err := i2.InstanceMetadata(context.Background(), testNode())
	require.NoError(t, err)

	addresses, err := nodehelpers.GetNodeAddressesFromNodeIP("10.0.1.155", metadata.NodeAddresses)
	require.NoError(t, err)
	require.Equal(t, []corev1.NodeAddress{
		{Type: corev1.NodeInternalIP, Address: "10.0.1.155"},
		{Type: corev1.NodeExternalIP, Address: "10.0.1.155"},
	}, addresses)
}

// OpenNebula sets ETHx_IP to an empty string when the NIC has no IPv4. The node must
// still be initialized, the node controller ignores an empty address list.
func TestInstanceMetadataEmptyIP(t *testing.T) {
	i2 := newTestInstances(t, `<ETH0_IP></ETH0_IP><ETH0_IP6>2001:db8::10</ETH0_IP6>`)
	metadata, err := i2.InstanceMetadata(context.Background(), testNode())
	require.NoError(t, err)
	require.Equal(t, "one://42", metadata.ProviderID)
	require.Empty(t, metadata.NodeAddresses)
}

func TestInstanceMetadataWithoutIP(t *testing.T) {
	_, err := newTestInstances(t, `<NETWORK>YES</NETWORK>`).InstanceMetadata(context.Background(), testNode())
	require.Error(t, err)
}
