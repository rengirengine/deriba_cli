package link

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestThroughputBetweenTwoReadings(t *testing.T) {
	earlier := Counters{
		ReceivedBytes:   1000,
		SentBytes:       500,
		ReceivedPackets: 10,
		SentPackets:     5,
	}
	later := Counters{
		ReceivedBytes:   1000 + 2_500_000,
		SentBytes:       500 + 250_000,
		ReceivedPackets: 2000,
		SentPackets:     300,
	}
	throughput := ThroughputBetween(earlier, later, 20*time.Second)
	if throughput.ReceivedBitsPerSecond != 1_000_000 || throughput.SentBitsPerSecond != 100_000 {
		t.Fatalf("throughput: %+v", throughput)
	}
	unknown := ThroughputBetween(earlier, later, 0)
	if !math.IsNaN(unknown.ReceivedBitsPerSecond) || !math.IsNaN(unknown.SentBitsPerSecond) {
		t.Fatalf("readings without time between them must give an unknown throughput: %+v", unknown)
	}
}

func TestThroughputAcrossARestartOfA32BitCounter(t *testing.T) {
	earlier := Counters{
		ReceivedBytes:   counterRangeOf32Bits - 4096,
		SentBytes:       7000,
		ReceivedPackets: 900,
		SentPackets:     90,
	}
	later := Counters{
		ReceivedBytes:   6144,
		SentBytes:       9000,
		ReceivedPackets: 950,
		SentPackets:     95,
	}
	throughput := ThroughputBetween(earlier, later, 8*time.Second)
	if throughput.ReceivedBitsPerSecond != 10240 || throughput.SentBitsPerSecond != 2000 {
		t.Fatalf("the bytes must be counted across the restart: %+v", throughput)
	}
}

func TestTrafficOfConsecutiveReadingsAddsUp(t *testing.T) {
	// The 32-bit counter of the received bytes increases by 3 GiB between two readings, so it restarts at zero
	// three times in four intervals.
	const bytesPerReading = 3 << 30
	traffic := Traffic{}
	previous := Counters{}
	for reading := 1; reading <= 4; reading++ {
		counters := Counters{
			ReceivedBytes:   uint64(reading) * bytesPerReading % counterRangeOf32Bits,
			SentBytes:       uint64(reading) * 1_000,
			ReceivedPackets: uint64(reading) * 2_000_000,
			SentPackets:     uint64(reading),
		}
		traffic = traffic.Plus(TrafficBetween(previous, counters))
		previous = counters
	}
	if traffic.ReceivedBytes != 4*bytesPerReading || traffic.SentBytes != 4_000 {
		t.Errorf("traffic = %+v, want 12 GiB received and 4,000 bytes sent", traffic)
	}
	throughput := traffic.Throughput(8 * time.Second)
	if throughput.ReceivedBitsPerSecond != 4*bytesPerReading || throughput.SentBitsPerSecond != 4_000 {
		t.Errorf("throughput = %+v, want as many bits per second as bytes in 8 seconds", throughput)
	}
	// The first and the last reading alone do not reveal the restarts.
	direct := TrafficBetween(Counters{}, previous)
	if direct.ReceivedBytes >= traffic.ReceivedBytes {
		t.Errorf("traffic between the first and the last reading = %+v, want less than the sum", direct)
	}

	// If a number is unknown in one interval, its sum is unknown.
	withUnknown := traffic.Plus(Traffic{ReceivedBytes: math.NaN(), SentBytes: 1})
	if !math.IsNaN(withUnknown.ReceivedBytes) || withUnknown.SentBytes != 4_001 {
		t.Errorf("sum with an unknown interval = %+v", withUnknown)
	}
	unknown := traffic.Throughput(0)
	if !math.IsNaN(unknown.ReceivedBitsPerSecond) || !math.IsNaN(unknown.SentBitsPerSecond) {
		t.Errorf("throughput over no time = %+v, want unknown rates", unknown)
	}
}

func TestThroughputIsUnknownAfterTheInterfaceWasCreatedAgain(t *testing.T) {
	earlier := Counters{
		ReceivedBytes:   3_000_000_000,
		SentBytes:       2_000_000_000,
		ReceivedPackets: 900,
		SentPackets:     800,
	}
	later := Counters{
		ReceivedBytes:   4096,
		SentBytes:       2048,
		ReceivedPackets: 3,
		SentPackets:     2,
	}
	throughput := ThroughputBetween(earlier, later, 8*time.Second)
	if !math.IsNaN(throughput.ReceivedBitsPerSecond) || !math.IsNaN(throughput.SentBitsPerSecond) {
		t.Fatalf("counters that all started at zero must give an unknown throughput: %+v", throughput)
	}
	// A counter above 4 GiB has 64 bits, so its decrease is not the restart of a 32-bit counter.
	earlier = Counters{ReceivedBytes: 9_000_000_000, ReceivedPackets: 1}
	later = Counters{ReceivedBytes: 10, ReceivedPackets: 2}
	if throughput := ThroughputBetween(earlier, later, time.Second); !math.IsNaN(throughput.ReceivedBitsPerSecond) {
		t.Fatalf("a 64-bit counter that decreased must give an unknown rate: %+v", throughput)
	}
}

func TestChannelOfFrequency(t *testing.T) {
	cases := []struct {
		frequencyMegahertz int
		channel            int
		bandGigahertz      float64
	}{
		{2412, 1, 2.4}, {2437, 6, 2.4}, {2472, 13, 2.4}, {2484, 14, 2.4},
		{5180, 36, 5}, {5745, 149, 5}, {5955, 1, 6}, {6415, 93, 6}, {900, 0, 0},
	}
	for _, testCase := range cases {
		channel, bandGigahertz := channelOfFrequency(testCase.frequencyMegahertz)
		if channel != testCase.channel || bandGigahertz != testCase.bandGigahertz {
			t.Errorf("%d MHz: channel %d in the %v GHz band, want channel %d in the %v GHz band",
				testCase.frequencyMegahertz, channel, bandGigahertz, testCase.channel, testCase.bandGigahertz)
		}
	}
}

func connectionOf(t *testing.T, answer string) *WiFi {
	t.Helper()
	reading, err := parseHelperOutput([]byte(answer))
	if err != nil {
		t.Fatal(err)
	}
	return reading.WiFi
}

func TestParseHelperOutput(t *testing.T) {
	wifi := connectionOf(t, `{"access_point":"A4:2B:B0:C1:D2:E3","band_gigahertz":5,"channel":36,
		"channel_width_megahertz":80,"interface_name":"en0","is_connected":true,"is_wifi":true,"network_name":"Home",
		"noise_dbm":-92,"phy_mode":"802.11ax","signal_dbm":-55,"transmit_rate_megabits_per_second":866}`)
	want := WiFi{NetworkName: "Home", AccessPoint: "a4:2b:b0:c1:d2:e3", Channel: 36, BandGigahertz: 5, ChannelWidthMegahertz: 80,
		SignalDBm: -55, NoiseDBm: -92, TransmitRateMegabitsPerSecond: 866, PHYMode: "802.11ax"}
	if *wifi != want {
		t.Fatalf("connection: %+v", *wifi)
	}
	if wifi.SignalToNoiseDecibels() != 37 {
		t.Fatalf("signal-to-noise ratio: %v", wifi.SignalToNoiseDecibels())
	}
	// macOS withholds the name and the access point from programs without permission for Location Services.
	wifi = connectionOf(t, `{"access_point":null,"band_gigahertz":2.4,"channel":1,"channel_width_megahertz":20,
		"interface_name":"en0","is_connected":true,"is_wifi":true,"network_name":null,"noise_dbm":null,"phy_mode":null,
		"signal_dbm":-49,"transmit_rate_megabits_per_second":null}`)
	if wifi.NetworkName != "" || wifi.AccessPoint != "" || wifi.SignalDBm != -49 || !math.IsNaN(wifi.NoiseDBm) ||
		!math.IsNaN(wifi.TransmitRateMegabitsPerSecond) || !math.IsNaN(wifi.SignalToNoiseDecibels()) {
		t.Fatalf("connection with withheld values: %+v", *wifi)
	}
	// Network names can contain control characters, because anyone nearby can choose them.
	wifi = connectionOf(t, `{"interface_name":"en0","is_connected":true,"is_wifi":true,"network_name":"Free\u001b]0;title\u0007Wi-Fi"}`)
	if wifi.NetworkName != "Free ]0;title Wi-Fi" {
		t.Fatalf("network name with control characters: %q", wifi.NetworkName)
	}
	for _, document := range []string{`{"interface_name":"en5","is_wifi":false}`, `{"interface_name":"en0","is_wifi":true,"is_connected":false}`} {
		wifi = connectionOf(t, document)
		if wifi != nil {
			t.Fatalf("%s must not be a connection: %+v", document, wifi)
		}
	}
	_, err := parseHelperOutput([]byte("not JSON"))
	if err == nil {
		t.Fatal("an answer that is not JSON must be an error")
	}
}

func TestTheReadingOfTheHelper(t *testing.T) {
	cases := []struct {
		answer             string
		wantWiFiInterface  bool
		wantIsSavingEnergy bool
	}{
		{`{"interface_name":"en5","is_wifi":false,"on_battery":false,"low_power_mode":false}`, false, false},
		{`{"interface_name":"en5","is_wifi":false,"on_battery":true,"low_power_mode":false}`, false, true},
		{`{"interface_name":"en0","is_wifi":true,"is_connected":false,"on_battery":false,"low_power_mode":true}`, true, true},
	}
	for _, testCase := range cases {
		reading, err := parseHelperOutput([]byte(testCase.answer))
		if err != nil {
			t.Fatal(err)
		}
		if *reading.IsWiFiInterface != testCase.wantWiFiInterface || *reading.IsSavingEnergy != testCase.wantIsSavingEnergy {
			t.Errorf("%s: Wi-Fi %v and saving %v, want %v and %v", testCase.answer,
				*reading.IsWiFiInterface, *reading.IsSavingEnergy, testCase.wantWiFiInterface, testCase.wantIsSavingEnergy)
		}
	}
}

func TestReadWithHelper(t *testing.T) {
	directory := t.TempDir()
	helper := filepath.Join(directory, "helper")
	script := "#!/bin/sh\nprintf '{\"interface_name\":\"%s\",\"is_wifi\":true,\"is_connected\":true,\"signal_dbm\":-61}' \"$1\"\n"
	if err := os.WriteFile(helper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	reading, err := readWithHelper(context.Background(), "en0", helper)
	if err != nil || reading.WiFi == nil || reading.WiFi.SignalDBm != -61 {
		t.Fatalf("connection: %+v, %v", reading.WiFi, err)
	}
	failing := filepath.Join(directory, "failing")
	if err := os.WriteFile(failing, []byte("#!/bin/sh\necho 'the interface is busy' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = readWithHelper(context.Background(), "en0", failing)
	if err == nil || !strings.Contains(err.Error(), "the interface is busy") {
		t.Fatalf("the error of a failed helper must contain its message: %v", err)
	}
	for _, missing := range []string{"", filepath.Join(directory, "missing")} {
		_, err = readWithHelper(context.Background(), "en0", missing)
		if err == nil || !strings.HasSuffix(err.Error(), "is not installed") {
			t.Fatalf("the error of a missing helper must say so: %v", err)
		}
	}
}

func TestParseIwLink(t *testing.T) {
	output := "Connected to A4:2B:B0:C1:D2:E3 (on wlan0)\n" +
		"\tSSID: Home Network\n" +
		"\tfreq: 5180.0\n" +
		"\tRX: 1234567 bytes (8910 packets)\n" +
		"\tTX: 123456 bytes (789 packets)\n" +
		"\tsignal: -52 dBm\n" +
		"\trx bitrate: 780.0 MBit/s VHT-MCS 8 80MHz short GI VHT-NSS 2\n" +
		"\ttx bitrate: 866.7 MBit/s VHT-MCS 9 80MHz short GI VHT-NSS 2\n" +
		"\n\tbss flags:\tshort-slot-time\n\tdtim period:\t1\n\tbeacon int:\t100\n"
	wifi, isConnected := parseIwLink(output)
	if !isConnected {
		t.Fatal("the interface is connected")
	}
	want := WiFi{NetworkName: "Home Network", AccessPoint: "a4:2b:b0:c1:d2:e3", Channel: 36, BandGigahertz: 5,
		ChannelWidthMegahertz: 80, SignalDBm: -52, NoiseDBm: math.NaN(), TransmitRateMegabitsPerSecond: 866.7, PHYMode: "802.11ac"}
	wifi.NoiseDBm, want.NoiseDBm = 0, 0 // NaN is not equal to itself
	if *wifi != want {
		t.Fatalf("connection: %+v", *wifi)
	}
	older := "Connected to 00:11:22:33:44:55 (on wlan0)\n\tSSID: Cafe\n\tfreq: 2437\n\tsignal: -70 dBm\n\ttx bitrate: 65.0 MBit/s MCS 7\n"
	wifi, isConnected = parseIwLink(older)
	if !isConnected || wifi.Channel != 6 || wifi.BandGigahertz != 2.4 || wifi.PHYMode != "802.11n" || wifi.ChannelWidthMegahertz != 0 {
		t.Fatalf("connection of an older access point: %+v", wifi)
	}
	for _, notConnected := range []string{"Not connected.\n", ""} {
		if _, isConnected = parseIwLink(notConnected); isConnected {
			t.Fatalf("%q is not a connection", notConnected)
		}
	}
}

func TestParseWirelessStatistics(t *testing.T) {
	content := "Inter-| sta-|   Quality        |   Discarded packets               | Missed | WE\n" +
		" face | tus | link level noise |  nwid  crypt   frag  retry   misc | beacon | 22\n" +
		" wlan0: 0000   70.  -40.  -256        0      0      0      0      0        0\n" +
		" wlan1: 0000   55.  -62.  -91.        0      0      0      0      0        0\n"
	signalDBm, noiseDBm := parseWirelessStatistics(content, "wlan0")
	if signalDBm != -40 || !math.IsNaN(noiseDBm) {
		t.Fatalf("wlan0: signal %v, noise %v", signalDBm, noiseDBm)
	}
	signalDBm, noiseDBm = parseWirelessStatistics(content, "wlan1")
	if signalDBm != -62 || noiseDBm != -91 {
		t.Fatalf("wlan1: signal %v, noise %v", signalDBm, noiseDBm)
	}
	signalDBm, noiseDBm = parseWirelessStatistics(content, "eth0")
	if !math.IsNaN(signalDBm) || !math.IsNaN(noiseDBm) {
		t.Fatalf("eth0 is not in the file: signal %v, noise %v", signalDBm, noiseDBm)
	}
}

func TestMeterMeasuresBetweenItsReadings(t *testing.T) {
	loopback := "lo0"
	if runtime.GOOS == "linux" {
		loopback = "lo"
	}
	meter, err := NewMeter(loopback)
	if err != nil {
		t.Fatal(err)
	}
	if meter.InterfaceName() != loopback {
		t.Errorf("InterfaceName = %q", meter.InterfaceName())
	}
	time.Sleep(20 * time.Millisecond)
	for reading := range 2 {
		throughput, err := meter.Read()
		if err != nil {
			t.Fatal(err)
		}
		// The rates are only unknown after the system created the interface again, which does not happen to the
		// loopback interface.
		if math.IsNaN(throughput.ReceivedBitsPerSecond) || throughput.ReceivedBitsPerSecond < 0 || throughput.SentBitsPerSecond < 0 {
			t.Errorf("reading %d: throughput = %+v", reading, throughput)
		}
		time.Sleep(20 * time.Millisecond)
	}
	_, err = NewMeter("deriba-test-missing0")
	if err == nil {
		t.Error("NewMeter returned a meter of an interface that does not exist")
	}
}

func TestStrengthOfSignal(t *testing.T) {
	unknown := math.NaN()
	for _, testCase := range []struct {
		signalDBm float64
		noiseDBm  float64
		want      SignalStrength
	}{
		{-40, -94, SignalStrong},
		{-60, -94, SignalStrong},
		{-61, -94, SignalModerate},
		{-70, -94, SignalModerate},
		{-71, -94, SignalWeak},
		{-90, -94, SignalWeak},
		// Even a strong signal is unreliable if the noise is high.
		{-52, -50, SignalWeak},
		{-62, -76, SignalWeak},
		{-62, -77, SignalModerate},
		{-52, unknown, SignalStrong},
		{-75, unknown, SignalWeak},
		{unknown, -90, ""},
		{unknown, unknown, ""},
	} {
		got := StrengthOfSignal(testCase.signalDBm, testCase.noiseDBm)
		if got != testCase.want {
			t.Errorf("a signal of %v dBm with a noise of %v dBm is %q, want %q", testCase.signalDBm, testCase.noiseDBm, got, testCase.want)
		}
	}
}
