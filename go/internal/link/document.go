package link

// This file contains the JSON forms of a sample and its Wi-Fi connection for the worker protocol, the status
// of the daemon and `deriba link --json`.

import "deriba/internal/jsonvalue"

// SampleDocument is the JSON form of a Sample. Unknown values are null.
type SampleDocument struct {
	InterfaceName         *string       `json:"interface_name"`
	TunnelInterfaceNames  []string      `json:"tunnel_interface_names"`
	ReceivedBitsPerSecond *float64      `json:"received_bits_per_second"`
	SentBitsPerSecond     *float64      `json:"sent_bits_per_second"`
	WiFi                  *WiFiDocument `json:"wifi"`
}

func (sample Sample) Document() SampleDocument {
	document := SampleDocument{
		InterfaceName:         jsonvalue.NullWhenZero(sample.InterfaceName),
		TunnelInterfaceNames:  append([]string{}, sample.TunnelInterfaceNames...),
		ReceivedBitsPerSecond: jsonvalue.RoundedOrNull(sample.Throughput.ReceivedBitsPerSecond),
		SentBitsPerSecond:     jsonvalue.RoundedOrNull(sample.Throughput.SentBitsPerSecond),
	}
	if sample.WiFi != nil {
		wifi := sample.WiFi.Document()
		document.WiFi = &wifi
	}
	return document
}

func (document SampleDocument) Sample() Sample {
	sample := Sample{
		InterfaceName:        jsonvalue.ZeroWhenNull(document.InterfaceName),
		TunnelInterfaceNames: document.TunnelInterfaceNames,
		Throughput: Throughput{
			ReceivedBitsPerSecond: jsonvalue.NaNWhenNull(document.ReceivedBitsPerSecond),
			SentBitsPerSecond:     jsonvalue.NaNWhenNull(document.SentBitsPerSecond),
		},
	}
	if document.WiFi != nil {
		wifi := document.WiFi.WiFi()
		sample.WiFi = &wifi
	}
	return sample
}

// WiFiDocument is the JSON form of a WiFi. Unknown values are null.
type WiFiDocument struct {
	NetworkName                   *string  `json:"network_name"`
	AccessPoint                   *string  `json:"access_point"`
	Channel                       *int     `json:"channel"`
	BandGigahertz                 *float64 `json:"band_gigahertz"`
	ChannelWidthMegahertz         *int     `json:"channel_width_megahertz"`
	SignalDBm                     *float64 `json:"signal_dbm"`
	NoiseDBm                      *float64 `json:"noise_dbm"`
	TransmitRateMegabitsPerSecond *float64 `json:"transmit_rate_megabits_per_second"`
	PHYMode                       *string  `json:"phy_mode"`
}

func (wifi WiFi) Document() WiFiDocument {
	document := WiFiDocument{
		NetworkName:                   jsonvalue.NullWhenZero(wifi.NetworkName),
		AccessPoint:                   jsonvalue.NullWhenZero(wifi.AccessPoint),
		Channel:                       jsonvalue.NullWhenZero(wifi.Channel),
		ChannelWidthMegahertz:         jsonvalue.NullWhenZero(wifi.ChannelWidthMegahertz),
		SignalDBm:                     jsonvalue.NullWhenNotFinite(wifi.SignalDBm),
		NoiseDBm:                      jsonvalue.NullWhenNotFinite(wifi.NoiseDBm),
		TransmitRateMegabitsPerSecond: jsonvalue.NullWhenNotFinite(wifi.TransmitRateMegabitsPerSecond),
		PHYMode:                       jsonvalue.NullWhenZero(wifi.PHYMode),
	}
	if wifi.BandGigahertz != 0 {
		document.BandGigahertz = jsonvalue.NullWhenNotFinite(wifi.BandGigahertz)
	}
	return document
}

func (document WiFiDocument) WiFi() WiFi {
	return WiFi{
		NetworkName:                   jsonvalue.ZeroWhenNull(document.NetworkName),
		AccessPoint:                   jsonvalue.ZeroWhenNull(document.AccessPoint),
		Channel:                       jsonvalue.ZeroWhenNull(document.Channel),
		BandGigahertz:                 jsonvalue.ZeroWhenNull(document.BandGigahertz),
		ChannelWidthMegahertz:         jsonvalue.ZeroWhenNull(document.ChannelWidthMegahertz),
		SignalDBm:                     jsonvalue.NaNWhenNull(document.SignalDBm),
		NoiseDBm:                      jsonvalue.NaNWhenNull(document.NoiseDBm),
		TransmitRateMegabitsPerSecond: jsonvalue.NaNWhenNull(document.TransmitRateMegabitsPerSecond),
		PHYMode:                       jsonvalue.ZeroWhenNull(document.PHYMode),
	}
}
