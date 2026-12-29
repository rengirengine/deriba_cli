// deriba-notifier posts one desktop notification to the macOS Notification Center and exits. For the
// recipient "notification", deribad runs this program instead of osascript, whose notifications appear under
// the name and icon of Script Editor. macOS shows the notifications of this program under the name of
// DeribaNotifier.app.
//
//   deriba-notifier --title TITLE --text TEXT   shows a notification
//   deriba-notifier --title TITLE               reads its text from the standard input, because
//                                               other users can read the arguments
//   deriba-notifier --check                     prints whether notifications are allowed
//   deriba-notifier --ask                       asks for the permission to show notifications
//   deriba-notifier --menu PROGRAM              shows the menu of Deriba (see menu.swift)
//
// Before the first notification, macOS asks the user to allow notifications from Deriba. If the user does not
// respond within 30 seconds, that notification is lost. For this reason, `deriba start` runs this program
// with --ask when it is started in a terminal. macOS asks only once. The user can change the decision in
// System Settings, under Notifications.
//
// If macOS does not show the notifications, the program prints the reason to standard error and exits with
// status 1. This also applies to --check and --ask.

import Foundation
import UserNotifications

let exitSuccess: Int32 = 0
let exitFailure: Int32 = 1
let exitUsage: Int32 = 2
let usage = "usage: deriba-notifier --title TITLE [--text TEXT] | --check | --ask | --menu PROGRAM"

// This is shorter than the 60 seconds after which the daemon kills the program, so that the error message of
// this program appears in the event log.
let answerTimeoutSeconds = 30.0

let requestedOptions: UNAuthorizationOptions = [.alert, .sound]

func printError(_ message: String) {
    try? FileHandle.standardError.write(contentsOf: Data(("deriba-notifier: " + message + "\n").utf8))
}

func value(after flag: String, in arguments: [String]) -> String? {
    guard let flagIndex = arguments.firstIndex(of: flag), flagIndex + 1 < arguments.count else {
        return nil
    }
    return arguments[flagIndex + 1]
}

// waitForAnswer waits for the completion handler of the notification center. After answerTimeoutSeconds, it
// prints the problem, such as "macOS did not show the notification", and returns false.
func waitForAnswer(_ answered: DispatchSemaphore, otherwise problem: String) -> Bool {
    if answered.wait(timeout: .now() + answerTimeoutSeconds) == .timedOut {
        printError("\(problem) within \(Int(answerTimeoutSeconds)) s")
        return false
    }
    return true
}

func describe(_ status: UNAuthorizationStatus) -> String {
    switch status {
    case .authorized:
        return "macOS shows the notifications of Deriba"
    case .provisional:
        return "macOS shows the notifications of Deriba only in the Notification Center"
    case .denied:
        return "the notifications are turned off. Open System Settings, select Notifications and then Deriba, and turn on the notifications"
    case .notDetermined:
        return "you have not decided yet whether Deriba may show notifications. macOS asks for your permission when you run `deriba alerts send-test`, or `deriba start` in a terminal"
    default:
        return "macOS returned the unknown permission \(status.rawValue) for the notifications of Deriba"
    }
}

// readStatus reads the current permission without requesting it. It returns nil after a timeout.
func readStatus(_ center: UNUserNotificationCenter) -> UNAuthorizationStatus? {
    let answered = DispatchSemaphore(value: 0)
    var authorizationStatus = UNAuthorizationStatus.notDetermined
    center.getNotificationSettings { settings in
        authorizationStatus = settings.authorizationStatus
        answered.signal()
    }
    guard waitForAnswer(answered, otherwise: "macOS did not return the notification settings of Deriba") else {
        return nil
    }
    return authorizationStatus
}

// reportRefusal prints an error if the status does not allow notifications, and returns the exit status.
func reportRefusal(_ status: UNAuthorizationStatus) -> Int32 {
    if status == .denied || status == .notDetermined {
        printError(describe(status))
        return exitFailure
    }
    return exitSuccess
}

func check(_ center: UNUserNotificationCenter) -> Int32 {
    guard let status = readStatus(center) else {
        return exitFailure
    }
    let exitStatus = reportRefusal(status)
    if exitStatus == exitSuccess {
        print(describe(status))
    }
    return exitStatus
}

// describeFailure returns the reason why a request for permission failed, or nil if the user allowed
// notifications.
func describeFailure(granted: Bool, error: Error?) -> String? {
    if let error = error {
        return "the request for permission to show notifications failed: \(error.localizedDescription)"
    }
    return granted ? nil : describe(.denied)
}

// ask requests permission if the user has not decided yet. It prints a line first, because the dialog of
// macOS appears outside the terminal.
func ask(_ center: UNUserNotificationCenter) -> Int32 {
    guard let status = readStatus(center) else {
        return exitFailure
    }
    if status != .notDetermined {
        return reportRefusal(status)
    }
    print("macOS is asking whether Deriba may show notifications. Allow the notifications if you want to receive alerts on this Mac.")
    let answered = DispatchSemaphore(value: 0)
    var failure: String?
    center.requestAuthorization(options: requestedOptions) { granted, error in
        failure = describeFailure(granted: granted, error: error)
        answered.signal()
    }
    guard waitForAnswer(answered, otherwise: "you did not allow the notifications") else {
        return exitFailure
    }
    if let failure = failure {
        printError(failure)
        return exitFailure
    }
    return exitSuccess
}

// show requests permission if the user has not decided yet, and then posts the notification.
func show(_ center: UNUserNotificationCenter, title: String, text: String) -> Int32 {
    let answered = DispatchSemaphore(value: 0)
    var failure: String?
    center.requestAuthorization(options: requestedOptions) { granted, error in
        failure = describeFailure(granted: granted, error: error)
        if failure != nil {
            answered.signal()
            return
        }
        let content = UNMutableNotificationContent()
        content.title = title
        content.body = text
        content.sound = .default
        let request = UNNotificationRequest(identifier: UUID().uuidString, content: content, trigger: nil)
        center.add(request) { error in
            if let error = error {
                failure = "macOS could not show the notification: \(error.localizedDescription)"
            }
            answered.signal()
        }
    }
    guard waitForAnswer(answered, otherwise: "macOS did not show the notification") else {
        return exitFailure
    }
    if let failure = failure {
        printError(failure)
        return exitFailure
    }
    return exitSuccess
}

func run(_ arguments: [String]) -> Int32 {
    // macOS starts the app without arguments when the user clicks one of its notifications.
    if arguments.isEmpty {
        return exitSuccess
    }
    if let program = value(after: "--menu", in: arguments) {
        showMenu(program: program)
    }
    if let program = value(after: "--menu-lines", in: arguments) {
        return printMenuLines(program: program, after: Array(arguments.drop { argument in argument != program }.dropFirst()))
    }
    if let directory = value(after: "--menu-log", in: arguments) {
        printConnection(directory: directory)
    }
    let center = UNUserNotificationCenter.current()
    if arguments == ["--check"] {
        return check(center)
    }
    if arguments == ["--ask"] {
        return ask(center)
    }
    guard let title = value(after: "--title", in: arguments) else {
        printError(usage)
        return exitUsage
    }
    let text = value(after: "--text", in: arguments)
        ?? String(decoding: FileHandle.standardInput.readDataToEndOfFile(), as: UTF8.self)
    return show(center, title: title, text: text)
}

exit(run(Array(CommandLine.arguments.dropFirst())))
