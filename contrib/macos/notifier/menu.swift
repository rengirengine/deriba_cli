// The menu bar item for the employees of a company. launchd starts it for each user at login:
//
//   deriba-notifier --menu PROGRAM         shows the menu until the user logs out
//   deriba-notifier --menu-lines PROGRAM [COMMAND]
//                                          prints the lines of the current menu, after a click
//   deriba-notifier --menu-log DIRECTORY   prints the changes of the connection (connection.swift)
//
// The texts come from the JSON output of `deriba --json` (wiki/json.md, "The card").

import AppKit

/// The fields of the card that the menu uses.
struct Card: Decodable, Equatable {
    struct Action: Decodable, Equatable {
        let label: String
        let repair: String
    }

    struct Undo: Decodable, Equatable {
        let label: String
        let recordId: String
    }

    struct Question: Decodable, Equatable {
        let about: String
        let text: String
    }

    let headline: String
    let isBroken: Bool
    let state: String
    let action: Action?
    let risk: String
    let advice: String
    let result: String
    let undo: Undo?
    let question: Question?

    static func read(_ data: Data) throws -> Card {
        let decoder = JSONDecoder()
        decoder.keyDecodingStrategy = .convertFromSnakeCase
        return try decoder.decode(Card.self, from: data)
    }
}

/// A line without a command is disabled.
struct MenuLine: Equatable {
    var text: String
    var command: [String] = []
    var isRepair = false
}

/// Returns all lines of the menu. A line with an empty text is a separator. The first line shows `failure`
/// unless it is empty. The last line informs employees that their company installed Deriba.
func menuLines(for card: Card?, isChecking: Bool, failure: String, company: String) -> [MenuLine] {
    let checking = "Deriba is determining why your internet connection is interrupted."
    var lines = isChecking ? [MenuLine(text: checking)] : menuLines(for: card)
    if !failure.isEmpty {
        lines = [MenuLine(text: failure), MenuLine(text: "")] + lines
    }
    if company.isEmpty {
        return lines
    }
    let notice = "\(company) uses Deriba to measure and repair the internet connection of this Mac."
    return lines + [MenuLine(text: ""), MenuLine(text: notice)]
}

private let notMeasuredYet = "Deriba has not measured your internet connection yet."

private func menuLines(for card: Card?) -> [MenuLine] {
    guard let card = card else {
        return [MenuLine(text: notMeasuredYet)]
    }
    var lines = [card.headline, card.result, card.advice].filter { text in !text.isEmpty }.map { text in MenuLine(text: text) }
    if card.state == "working" {
        return lines
    }
    lines.append(MenuLine(text: ""))
    if let action = card.action {
        lines.append(MenuLine(text: action.label, command: ["fix", action.repair, "--json"], isRepair: true))
        if !card.risk.isEmpty {
            lines.append(MenuLine(text: card.risk))
        }
    } else {
        lines.append(MenuLine(text: "Repair Internet Connection", command: ["fix", "--json"], isRepair: true))
    }
    if let undo = card.undo {
        lines.append(MenuLine(text: undo.label, command: ["undo", undo.recordId, "--json"], isRepair: true))
    }
    if let question = card.question, question.about != "recorder" {
        lines.append(MenuLine(text: ""))
        lines.append(MenuLine(text: question.text))
        lines.append(MenuLine(text: "Yes", command: ["answer", question.about, "yes"]))
        lines.append(MenuLine(text: "No", command: ["answer", question.about, "no"]))
    }
    return lines
}

/// The recorder has finished any automatic repair by this time (go/internal/watch).
let secondsOfChecking = 120

/// Returns the text beside the icon. secondsOfProblem is nil if there is no problem, and the text is then
/// empty.
func menuBarText(for card: Card?, secondsOfRepair: Int?, secondsOfProblem: Int?) -> String {
    if let seconds = secondsOfRepair {
        return "Repairing… \(seconds) s"
    }
    guard let seconds = secondsOfProblem else {
        return ""
    }
    if card?.state == "working" {
        return "Repairing connection…"
    }
    return seconds < secondsOfChecking ? "Checking connection problem…" : "Connection problem"
}

/// Returns the description of the icon for VoiceOver. A text beside the icon already names the problem.
func iconDescription(for card: Card?, text: String) -> String {
    text.isEmpty ? "Deriba: " + (card?.headline ?? notMeasuredYet) : "Deriba"
}

/// Runs a deriba command and passes each JSON document of its output to onDocument. During a repair,
/// documents have a single line. Otherwise, they span several lines. The result is the error message, or an
/// empty string after success.
@discardableResult
func runDeriba(_ program: String, _ arguments: [String], onDocument: (Data) -> Void) -> String {
    let process = Process()
    let output = Pipe()
    let problems = Pipe()
    process.executableURL = URL(fileURLWithPath: program)
    process.arguments = arguments
    process.standardInput = FileHandle.nullDevice
    process.standardOutput = output
    process.standardError = problems
    do {
        try process.run()
    } catch {
        return "macOS could not start the program \(program): \(error.localizedDescription)"
    }
    var buffer = Data()
    var document = Data()
    while true {
        let chunk = output.fileHandleForReading.availableData
        if chunk.isEmpty {
            break
        }
        buffer.append(chunk)
        while let end = buffer.firstIndex(of: UInt8(ascii: "\n")) {
            document.append(buffer[buffer.startIndex...end])
            buffer.removeSubrange(buffer.startIndex...end)
            if (try? JSONSerialization.jsonObject(with: document)) != nil {
                onDocument(document)
                document.removeAll()
            }
        }
    }
    // Reading this pipe after the output is safe, because the few sentences on standard error fit into its
    // buffer.
    let problem = String(decoding: problems.fileHandleForReading.readDataToEndOfFile(), as: UTF8.self)
    process.waitUntilExit()
    return process.terminationStatus == 0 ? "" : sentence(of: problem)
}

/// Returns the first error message as a sentence, without the prefix "deriba: ". Lines with the prefix
/// "deriba: note: " are skipped.
func sentence(of problem: String) -> String {
    let messages = problem.split(separator: "\n").filter { line in line.hasPrefix("deriba: ") && !line.hasPrefix("deriba: note: ") }
    guard let text = messages.first?.dropFirst("deriba: ".count) else {
        return ""
    }
    return text.prefix(1).uppercased() + text.dropFirst() + (text.hasSuffix(".") ? "" : ".")
}

/// Returns the name of the company that manages this Mac, or an empty string.
func nameOfCompany(_ program: String) -> String {
    struct Membership: Decodable {
        let company: String
    }
    var company = ""
    runDeriba(program, ["connect", "--json"]) { document in
        company = (try? JSONDecoder().decode(Membership.self, from: document))?.company ?? ""
    }
    return company
}

func secondsSince(_ start: Date) -> Int {
    Int(Date().timeIntervalSince(start))
}

final class EmployeeMenu: NSObject {
    private let program: String
    private let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
    /// A serial queue, so that an older card cannot replace a newer one.
    private let commands = DispatchQueue(label: "org.deriba.menu.commands", qos: .utility)
    private var card: Card?
    private var company = ""
    /// The error message of the last command. It is empty if the command succeeded or if a problem has ended
    /// since then.
    private var failure = ""
    private var startOfRepair: Date?
    private var startOfProblem: Date?
    /// True after the connection was lost, until a new card describes the problem.
    private var isChecking = false
    private var changeCount = 0
    private var readingCount = 0
    private var watch: ConnectionWatch?
    private var clock: Timer?

    init(program: String) {
        self.program = program
        super.init()
        item.menu = NSMenu()
        item.menu?.autoenablesItems = false
        draw()
        watch = ConnectionWatch { [weak self] connection in self?.connectionChanged(to: connection) }
        readAlways()
    }

    /// Reads the card every 30 seconds, or every 10 seconds during a problem.
    private func readAlways() {
        watch?.followLog()
        if readingCount % Self.readingsForCompany == 0 {
            readCompany()
        }
        readingCount += 1
        read {
            let pause: TimeInterval = self.startOfProblem != nil || self.watch?.connection == .lost ? 10 : 30
            DispatchQueue.main.asyncAfter(deadline: .now() + pause) { self.readAlways() }
        }
    }

    /// The name of the company rarely changes, so it is read only on every 20th reading of the card.
    private static let readingsForCompany = 20

    private func readCompany() {
        commands.async { [program] in
            let company = nameOfCompany(program)
            DispatchQueue.main.async { self.company = company }
        }
    }

    /// Reads the card immediately. If the connection was lost, the menu shows this before the new card
    /// arrives, because the previous card still reports a working connection.
    private func connectionChanged(to connection: Connection) {
        changeCount += 1
        if connection != .doubtful {
            isChecking = connection == .lost
        }
        draw()
        let change = changeCount
        read {
            if self.changeCount == change {
                self.isChecking = false
                self.draw()
            }
        }
    }

    private func read(then finish: @escaping () -> Void = {}) {
        perform(["--json"]) { _ in finish() }
    }

    /// Runs a command and shows each card in its output. The completion handler receives the error message.
    private func perform(_ arguments: [String], then finish: @escaping (String) -> Void) {
        commands.async { [program] in
            let failure = runDeriba(program, arguments) { document in
                guard let card = try? Card.read(document) else {
                    return
                }
                DispatchQueue.main.async {
                    self.card = card
                    self.draw()
                }
            }
            DispatchQueue.main.async { finish(failure) }
        }
    }

    private func draw() {
        let isBroken = isChecking || card?.isBroken == true
        if startOfProblem != nil && !isBroken {
            failure = ""
        }
        startOfProblem = isBroken ? startOfProblem ?? Date() : nil
        let seconds = startOfRepair.map(secondsSince)
        let text = menuBarText(for: card, secondsOfRepair: seconds, secondsOfProblem: startOfProblem.map(secondsSince))
        let symbol = text.isEmpty ? "network" : "exclamationmark.triangle.fill"
        let image = NSImage(
            systemSymbolName: seconds == nil ? symbol : "wrench.fill", accessibilityDescription: iconDescription(for: card, text: text)
        )
        item.button?.image = image
        item.button?.imagePosition = .imageLeading
        item.button?.title = text.isEmpty ? "" : " " + text
        guard let menu = item.menu else {
            return
        }
        menu.removeAllItems()
        for line in menuLines(for: card, isChecking: isChecking, failure: failure, company: company) {
            menu.addItem(menuItem(for: line))
        }
    }

    private func menuItem(for line: MenuLine) -> NSMenuItem {
        if line.text.isEmpty {
            return .separator()
        }
        let menuItem = NSMenuItem(title: line.text, action: #selector(select(_:)), keyEquivalent: "")
        menuItem.target = self
        menuItem.representedObject = line
        menuItem.isEnabled = !line.command.isEmpty && startOfRepair == nil
        return menuItem
    }

    @objc private func select(_ sender: NSMenuItem) {
        guard let line = sender.representedObject as? MenuLine, startOfRepair == nil else {
            return
        }
        failure = ""
        if line.isRepair {
            startOfRepair = Date()
            clock = Timer.scheduledTimer(withTimeInterval: 1, repeats: true) { [weak self] _ in self?.draw() }
            draw()
        }
        perform(line.command) { failure in
            self.failure = failure
            // The employee can start a repair while the answer to a question still waits in the queue.
            if line.isRepair {
                self.clock?.invalidate()
                self.startOfRepair = nil
            }
            self.draw()
            self.read()
        }
    }
}

func showMenu(program: String) -> Never {
    let application = NSApplication.shared
    application.setActivationPolicy(.accessory)
    let menu = EmployeeMenu(program: program)
    withExtendedLifetime(menu) { application.run() }
    exit(exitSuccess)
}

/// Prints the menu for the tests. The command represents a previous click and can be empty.
func printMenuLines(program: String, after command: [String]) -> Int32 {
    var card: Card?
    let failure = command.isEmpty ? "" : runDeriba(program, command) { _ in }
    runDeriba(program, ["--json"]) { document in card = try? Card.read(document) }
    // The text of a problem changes after secondsOfChecking.
    for seconds in card?.isBroken == true ? [0, secondsOfChecking] : [nil] {
        print("[\(menuBarText(for: card, secondsOfRepair: nil, secondsOfProblem: seconds))]")
    }
    for line in menuLines(for: card, isChecking: false, failure: failure, company: nameOfCompany(program)) {
        print(line.command.isEmpty ? line.text : "\(line.text) -> \(line.command.joined(separator: " "))")
    }
    return card == nil ? exitFailure : exitSuccess
}
