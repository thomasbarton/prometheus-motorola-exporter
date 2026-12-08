package hnap

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Modems pad some cells with spaces. Trimming happens once, in
// plustable.Parse; these tests go through UnmarshalJSON from raw HNAP JSON so
// they fail if that trimming is ever lost.

func TestDownstreamChannelResponse_PaddedCells(t *testing.T) {
	// Rows from an MB8600 response (see actions.go). Channel 8 reports its SNR
	// as " 0.0".
	const data = `{"MotoConnDownstreamChannel": "1^Locked^QAM256^33^663.0^-9.3^38.8^42325^10482^|+|8^Locked^Unknown^11^525.0^-9.9^ 0.0^0^0^|+|33^Locked^OFDM PLC^159^722.0^-8.4^21.5^-1773898168^1086340^"}`

	var resp DownstreamChannelResponse
	require.NoError(t, json.Unmarshal([]byte(data), &resp))
	require.Len(t, resp.Channels, 3)

	padded := resp.Channels[1]
	assert.Equal(t, int64(8), padded.ID)
	assert.Equal(t, "Locked", padded.LockStatus)
	assert.Equal(t, "Unknown", padded.Modulation)
	assert.Equal(t, int64(11), padded.ChannelID)
	assert.InDelta(t, 525e6, padded.Frequency, 1)
	assert.InDelta(t, -9.9, padded.DecibelMillivolts, 1e-9)
	assert.InDelta(t, 0.0, padded.Signal, 1e-9)
	assert.Equal(t, int64(0), padded.Corrected)
	assert.Equal(t, int64(0), padded.Uncorrected)

	// Trimming must leave spaces inside a cell alone.
	plc := resp.Channels[2]
	assert.Equal(t, "OFDM PLC", plc.Modulation)

	// The modem prints its 32-bit counters as signed: -1773898168 is
	// 2521069128 corrected.
	assert.Equal(t, int64(2521069128), plc.Corrected)
	assert.Equal(t, int64(1086340), plc.Uncorrected)
}

func TestUpstreamChannelResponse_PaddedCells(t *testing.T) {
	// Row 1 is from jahkeup/prometheus-moto-exporter#35, row 4 from a DS8611.
	const data = `{"MotoConnUpstreamChannel": "1^Locked^OFDMA^1^0^ 0.0^ 0.0^|+|4^Locked^OFDMA^4^12000^ 4.6^35.2^"}`

	var resp UpstreamChannelResponse
	require.NoError(t, json.Unmarshal([]byte(data), &resp))
	require.Len(t, resp.Channels, 2)

	zero := resp.Channels[0]
	assert.Equal(t, int64(1), zero.ID)
	assert.Equal(t, "OFDMA", zero.Modulation)
	assert.InDelta(t, 0.0, zero.Frequency, 1e-9)
	assert.InDelta(t, 0.0, zero.DecibelMillivolts, 1e-9)

	ds8611 := resp.Channels[1]
	assert.Equal(t, int64(4), ds8611.ID)
	assert.Equal(t, "Locked", ds8611.LockStatus)
	assert.Equal(t, "OFDMA", ds8611.Modulation)
	assert.Equal(t, int64(4), ds8611.Channel)
	assert.Equal(t, int64(12000*1000), ds8611.SymbolRate)
	assert.InDelta(t, 4.6e6, ds8611.Frequency, 1)
	assert.InDelta(t, 35.2, ds8611.DecibelMillivolts, 1e-9)
}
