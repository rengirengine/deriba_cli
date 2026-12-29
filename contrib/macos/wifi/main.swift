// deriba-wifi prints the Wi-Fi connection of one interface and the power state of the Mac as a JSON document.
// Deriba runs this program, because Go cannot call the frameworks CoreWLAN and IOKit without cgo.
//
//   deriba-wifi INTERFACE
//
// If the interface is not a Wi-Fi interface, the document contains only "interface_name", "is_wifi": false
// and the power state. Unknown values of a Wi-Fi interface are null.
//
// "on_battery" is true if the Mac runs on its internal battery. "low_power_mode" is true if Low Power Mode is
// on. Deriba pings less often in both cases.
//
// macOS reveals the network name (SSID) and the address of the access point (BSSID) only to programs with
// permission for Location Services. Both are null without this permission. The signal, the noise, the channel
// and the rate do not require it.

import CoreWLAN
import Foundation
import IOKit.ps

let exitSuccess: Int32 = 0
let exitFailure: Int32 = 1
let exitUsage: Int32 = 2
let usage = "usage: deriba-wifi INTERFACE"

// The error of this write is ignored, because the program has no other output for it.
func printError(_ message: String) {
    try? FileHandle.standardError.write(contentsOf: Data(("deriba-wifi: " + message + "\n").utf8))
}

// The enumerations of CoreWLAN are compared by raw value, so that the program also builds with an SDK that
// lacks the latest cases.

// These are the raw values of CWChannelBand.
func bandGigahertz(_ channel: CWChannel) -> Any {
    switch channel.channelBand.rawValue {
    case 1: return NSDecimalNumber(string: "2.4")
    case 2: return 5
    case 3: return 6
    default: return NSNull()
    }
}

// These are the raw values of CWChannelWidth.
func widthMegahertz(_ channel: CWChannel) -> Any {
    switch channel.channelWidth.rawValue {
    case 1: return 20
    case 2: return 40
    case 3: return 80
    case 4: return 160
    case 5: return 320
    default: return NSNull()
    }
}

// These are the raw values of CWPHYMode.
func phyMode(_ interface: CWInterface) -> Any {
    switch interface.activePHYMode().rawValue {
    case 1: return "802.11a"
    case 2: return "802.11b"
    case 3: return "802.11g"
    case 4: return "802.11n"
    case 5: return "802.11ac"
    case 6: return "802.11ax"
    case 7: return "802.11be"
    default: return NSNull()
    }
}

func orNull(_ value: String?) -> Any {
    guard let value = value, !value.isEmpty else {
        return NSNull()
    }
    return value
}

// describe returns the document of a Wi-Fi interface. CoreWLAN reports a signal of 0 dBm and a rate of 0 for
// an interface without a connection.
func describe(_ interface: CWInterface, name: String) -> [String: Any] {
    let channel = interface.wlanChannel()
    let signal = interface.rssiValue()
    let noise = interface.noiseMeasurement()
    let rate = interface.transmitRate()
    let isConnected = interface.powerOn() && channel != nil && signal != 0
    var document: [String: Any] = [
        "interface_name": name,
        "is_wifi": true,
        "is_connected": isConnected,
        "network_name": orNull(interface.ssid()),
        "access_point": orNull(interface.bssid()),
        "channel": NSNull(),
        "band_gigahertz": NSNull(),
        "channel_width_megahertz": NSNull(),
        "signal_dbm": signal != 0 ? signal : NSNull() as Any,
        "noise_dbm": noise != 0 ? noise : NSNull() as Any,
        "transmit_rate_megabits_per_second": rate > 0 ? rate : NSNull() as Any,
        "phy_mode": phyMode(interface),
    ]
    if let channel = channel {
        document["channel"] = channel.channelNumber
        document["band_gigahertz"] = bandGigahertz(channel)
        document["channel_width_megahertz"] = widthMegahertz(channel)
    }
    return document
}

// isOnBattery returns false if a UPS supplies the Mac, because energy saving is intended for portable use.
func isOnBattery() -> Bool {
    guard let powerSources = IOPSCopyPowerSourcesInfo()?.takeRetainedValue(),
          let source = IOPSGetProvidingPowerSourceType(powerSources)?.takeUnretainedValue() else {
        return false
    }
    return source as String == kIOPMBatteryPowerKey
}

func run(_ arguments: [String]) -> Int32 {
    guard arguments.count == 1, let name = arguments.first, !name.hasPrefix("-") else {
        printError(usage)
        return exitUsage
    }
    var document: [String: Any]
    if let interface = CWWiFiClient.shared().interface(withName: name), interface.interfaceName == name {
        document = describe(interface, name: name)
    } else {
        document = ["interface_name": name, "is_wifi": false]
    }
    document["on_battery"] = isOnBattery()
    document["low_power_mode"] = ProcessInfo.processInfo.isLowPowerModeEnabled
    guard let encoded = try? JSONSerialization.data(withJSONObject: document, options: [.sortedKeys]) else {
        printError("cannot convert the data of the Wi-Fi connection to JSON")
        return exitFailure
    }
    // write(contentsOf:) throws an error if the reader has closed the pipe. The older write(_:) would
    // terminate this program with a crash report.
    do {
        try FileHandle.standardOutput.write(contentsOf: encoded + Data("\n".utf8))
    } catch {
        printError("cannot write the data of the Wi-Fi connection to the standard output")
        return exitFailure
    }
    return exitSuccess
}

exit(run(Array(CommandLine.arguments.dropFirst())))
