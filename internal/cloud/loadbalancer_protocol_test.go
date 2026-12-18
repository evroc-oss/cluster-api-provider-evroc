// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: 2026 evroc

package cloud

import (
	"testing"

	lbtypes "github.com/evroc-oss/evroc-go-sdk/types/loadbalancer"
	"github.com/stretchr/testify/assert"
)

func TestBackendIPProtocol(t *testing.T) {
	tests := []struct {
		stackType string
		want      lbtypes.BackendserviceSpecIpProtocolSelection
	}{
		{stackType: "", want: lbtypes.IPv4},
		{stackType: "ipv4-only", want: lbtypes.IPv4},
		{stackType: "dual-stack", want: lbtypes.IPv4},
		{stackType: "ipv6-only", want: lbtypes.IPv6},
	}

	for _, tt := range tests {
		t.Run(tt.stackType, func(t *testing.T) {
			assert.Equal(t, tt.want, backendIPProtocol(tt.stackType))
		})
	}
}
