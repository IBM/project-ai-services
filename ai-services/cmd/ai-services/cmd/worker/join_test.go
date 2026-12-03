package worker

import (
	"strings"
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

func TestNormalizeGatewayFingerprint(t *testing.T) {
	const want = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"

	t.Run("accepted forms are normalized to lowercase hex", func(t *testing.T) {
		for _, in := range []string{
			want,
			strings.ToUpper(want),
			"sha256:" + want,
			"00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF",
		} {
			got, err := normalizeGatewayFingerprint(in)
			require.NoError(t, err, in)
			assert.Equal(t, want, got)
		}
	})

	t.Run("a malformed fingerprint is rejected before anything is deployed", func(t *testing.T) {
		for _, bad := range []string{"not-hex", "abcd", want + "00", "$(touch /tmp/x)"} {
			_, err := normalizeGatewayFingerprint(bad)
			require.Error(t, err, bad)
			assert.Contains(t, err.Error(), "invalid --"+constants.GatewayFingerprintFlag)
		}
	})
}
