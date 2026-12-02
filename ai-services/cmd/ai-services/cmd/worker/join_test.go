package worker

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/project-ai-services/ai-services/internal/pkg/constants"
)

func TestJoinCmd_GatewayFingerprintFlag(t *testing.T) {
	c := newJoinCmd()

	f := c.Flags().Lookup(constants.GatewayFingerprintFlag)
	require.NotNil(t, f, "worker join must expose --gateway-fingerprint")
	assert.Equal(t, "gateway-fingerprint", f.Name)
	assert.Empty(t, f.DefValue)

	// Required on `join`, so a first enrollment can never be started without a pin.
	assert.Contains(t, f.Annotations, "cobra_annotation_bash_completion_one_required_flag")
}

func TestGrpcStreamCmd_GatewayFingerprintFlagOptional(t *testing.T) {
	c := newGrpcStreamCmd()

	f := c.Flags().Lookup(constants.GatewayFingerprintFlag)
	require.NotNil(t, f, "worker grpcstream must accept --gateway-fingerprint")

	// Optional here: an already-enrolled worker restarting in its pod has no
	// token or fingerprint and reconnects with its stored credentials.
	assert.NotContains(t, f.Annotations, "cobra_annotation_bash_completion_one_required_flag")
}
