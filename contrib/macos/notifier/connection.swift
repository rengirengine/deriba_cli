// This file detects within seconds that the Mac has lost its internet connection. It does not send packets.
// It reads the ping log of the recorder, which pings several servers every second, or every 5 seconds on
// battery power. NWPathMonitor reports when the Mac is not connected to any network.

import Foundation
import Network

/// The state of the connection according to the latest pings, before `deriba --json` has reported a cause.
enum Connection: String {
    case works
    /// Most servers did not respond to the latest ping. This can be a brief disturbance.
    case doubtful
    case lost
}

/// The results of the latest pings in the log. go/internal/pinglog/codec.go describes the format of the
/// lines.
struct NewestPings {
    private struct Line: Decodable {
        let from: Double
        let pings: [[Double]]
    }

    /// The pings to one server. Times are in milliseconds.
    private struct Series {
        var newest = 0.0
        var newestAnswer = 0.0
        var lostInARow = 0
    }

    /// A server is ignored if its latest ping is older than this, compared with the latest ping of all
    /// servers.
    private static let shownMilliseconds = 15_000.0
    /// A server counts as unreachable after this number of consecutive lost pings.
    private static let mostLostInARow = 2

    private var series: [Double: Series] = [:]

    mutating func add(_ text: Data) {
        // Earlier pings are obsolete after sleep and after a change of the system clock.
        if text.starts(with: Data(#"{"pause":"#.utf8)) || text.starts(with: Data(#"{"clock_set_back":"#.utf8)) {
            series.removeAll()
        }
        guard text.starts(with: Data(#"{"from":"#.utf8)), let line = try? JSONDecoder().decode(Line.self, from: text) else {
            return
        }
        for ping in line.pings where ping.count == 3 {
            let (number, time, microseconds) = (ping[0], line.from + ping[1], ping[2])
            var one = series[number] ?? Series()
            one.newest = max(one.newest, time)
            // A lost ping has a negative round-trip time.
            if microseconds >= 0 {
                one.newestAnswer = max(one.newestAnswer, time)
                one.lostInARow = 0
            } else {
                one.lostInARow += 1
            }
            series[number] = one
        }
    }

    /// The state of most servers that have responded before. It is nil if there is no such server with a
    /// recent ping.
    var connection: Connection? {
        let newest = series.values.map(\.newest).max() ?? 0
        let present = series.values.filter { one in one.newestAnswer > 0 && newest - one.newest < Self.shownMilliseconds }
        guard !present.isEmpty else {
            return nil
        }
        func areMost(_ isFailing: (Series) -> Bool) -> Bool {
            present.filter(isFailing).count * 2 > present.count
        }
        if areMost({ one in one.lostInARow >= Self.mostLostInARow }) {
            return .lost
        }
        return areMost({ one in one.lostInARow > 0 }) ? .doubtful : .works
    }
}

/// Reads the log of the recorder and reports changes of the connection.
final class PingLog {
    /// The log of a recorder that is installed for all users (go/internal/paths).
    static let directoryOfAllUsers = "/Library/Application Support/Deriba/data/deriba/pings"
    /// The last 64 KiB of a file cover more than one minute.
    private static let readBytes: UInt64 = 65_536

    private let directory: String
    private let onChange: (Connection) -> Void
    private var name = ""
    private var pings = NewestPings()
    private var connection = Connection.works
    private var unfinishedLine = Data()
    private var ofDirectory: DispatchSourceFileSystemObject?
    private var ofFile: DispatchSourceFileSystemObject?

    init(directory: String, onChange: @escaping (Connection) -> Void) {
        self.directory = directory
        self.onChange = onChange
    }

    /// Opens the latest file. The recorder starts a new file regularly. The directory may not exist yet, so
    /// the menu calls this method repeatedly.
    func follow() {
        if ofDirectory == nil {
            ofDirectory = watch(open(directory, O_EVTONLY)) { [weak self] in self?.follow() }
        }
        let names = (try? FileManager.default.contentsOfDirectory(atPath: directory)) ?? []
        guard let newest = names.filter({ name in name.hasSuffix(".jsonl") }).max(), newest != name,
              let file = FileHandle(forReadingAtPath: directory + "/" + newest) else {
            return
        }
        name = newest
        pings = NewestPings()
        unfinishedLine.removeAll()
        let length = file.seekToEndOfFile()
        file.seek(toFileOffset: length > Self.readBytes ? length - Self.readBytes : 0)
        ofFile?.cancel()
        ofFile = watch(dup(file.fileDescriptor)) { [weak self] in self?.read(file) }
        read(file)
    }

    private func watch(_ descriptor: Int32, then act: @escaping () -> Void) -> DispatchSourceFileSystemObject? {
        guard descriptor >= 0 else {
            return nil
        }
        let source = DispatchSource.makeFileSystemObjectSource(fileDescriptor: descriptor, eventMask: .write, queue: .main)
        source.setEventHandler(handler: act)
        source.setCancelHandler { close(descriptor) }
        source.resume()
        return source
    }

    private func read(_ file: FileHandle) {
        unfinishedLine.append(file.readDataToEndOfFile())
        while let end = unfinishedLine.firstIndex(of: UInt8(ascii: "\n")) {
            pings.add(Data(unfinishedLine[unfinishedLine.startIndex..<end]))
            unfinishedLine.removeSubrange(unfinishedLine.startIndex...end)
        }
        // Keep the previous state if the log contains no information about the connection.
        guard let present = pings.connection, present != connection else {
            return
        }
        connection = present
        onChange(present)
    }
}

/// Combines the ping log with the network state from macOS and reports changes of the connection.
final class ConnectionWatch {
    /// After sleep, a Mac needs a few seconds to reconnect to its network.
    private static let toleratedSeconds = 3.0

    private let onChange: (Connection) -> Void
    private let monitor = NWPathMonitor()
    private var log: PingLog?
    private var inLog = Connection.works
    private var isWithoutNetwork = false
    private(set) var connection = Connection.works

    init(onChange: @escaping (Connection) -> Void) {
        self.onChange = onChange
        log = PingLog(directory: PingLog.directoryOfAllUsers) { [weak self] connection in
            self?.inLog = connection
            self?.decide()
        }
        monitor.pathUpdateHandler = { [weak self] path in self?.networkChanged(isGone: path.status == .unsatisfied) }
        monitor.start(queue: .main)
    }

    func followLog() {
        log?.follow()
    }

    private func networkChanged(isGone: Bool) {
        guard isGone else {
            isWithoutNetwork = false
            decide()
            return
        }
        DispatchQueue.main.asyncAfter(deadline: .now() + Self.toleratedSeconds) { [weak self] in
            self?.isWithoutNetwork = self?.monitor.currentPath.status == .unsatisfied
            self?.decide()
        }
    }

    private func decide() {
        let present = isWithoutNetwork ? .lost : inLog
        if present != connection {
            connection = present
            onChange(present)
        }
    }
}

/// Prints each change of the connection according to the log in the directory. menu-test.sh uses this
/// function.
func printConnection(directory: String) -> Never {
    let log = PingLog(directory: directory) { connection in
        print(connection.rawValue)
        fflush(stdout)
    }
    log.follow()
    withExtendedLifetime(log) { dispatchMain() }
}
