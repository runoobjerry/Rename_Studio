import AppKit
import Darwin
import Foundation

private struct SessionRecord: Decodable {
    let instanceID: String
    let pid: Int32

    private enum CodingKeys: String, CodingKey {
        case instanceID = "instance_id"
        case pid
    }
}

private final class BoundedStderrCollector {
    private let maxBytes: Int
    private let lock = NSLock()
    private var buffer = Data()

    init(maxBytes: Int = 8192) {
        self.maxBytes = maxBytes
    }

    func append(_ chunk: Data) {
        guard !chunk.isEmpty else { return }
        lock.lock()
        defer { lock.unlock() }
        buffer.append(chunk)
        if buffer.count > maxBytes {
            buffer.removeFirst(buffer.count - maxBytes)
        }
    }

    func snapshotText() -> String {
        lock.lock()
        let copy = buffer
        lock.unlock()
        return String(decoding: copy, as: UTF8.self)
    }
}

private enum HostStartupError: LocalizedError {
    case missingBackendBinary(String)

    var errorDescription: String? {
        switch self {
        case .missingBackendBinary(let path):
            return "Backend executable not found: \(path)"
        }
    }
}

private final class AppDelegate: NSObject, NSApplicationDelegate {
    private let webUIURL = URL(string: "http://localhost:8000")!
    private let healthURL = URL(string: "http://127.0.0.1:8000/api/health")!
    private let readinessPollInterval: TimeInterval = 0.1
    private let readinessTimeout: TimeInterval = 15.0
    private let shutdownTimeout: TimeInterval = 15.0
    private let maxReasonLength = 500

    private var statusItem: NSStatusItem?
    private var openMenuItem: NSMenuItem?
    private var quitMenuItem: NSMenuItem?

    private var backendProcess: Process?
    // Keep the write end open so the Go backend receives EOF if this host crashes or is killed.
    private var stdinPipe: Pipe?
    private var stderrPipe: Pipe?
    private var stderrCollector: BoundedStderrCollector?
    private var dataDirURL: URL?

    private var readinessDeadline: Date?
    private var readinessTimer: Timer?
    private var killTimer: Timer?
    private var probeInFlight = false
    private var hasOpenedInitialBrowser = false
    private var isShuttingDown = false
    private var awaitingTerminateReply = false
    private var hasPresentedStartupError = false

    private var isChineseLocale: Bool {
        Locale.preferredLanguages.first?.lowercased().hasPrefix("zh") == true
    }

    private lazy var localSession: URLSession = {
        let config = URLSessionConfiguration.ephemeral
        // Local health checks must bypass any system HTTP/SOCKS proxy.
        config.connectionProxyDictionary = [:]
        config.requestCachePolicy = .reloadIgnoringLocalCacheData
        config.timeoutIntervalForRequest = 1.5
        config.timeoutIntervalForResource = 1.5
        return URLSession(configuration: config)
    }()

    func applicationDidFinishLaunching(_ notification: Notification) {
        setupMenuBar()
        startBackend()
    }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        if !isShuttingDown {
            openWebUI()
        }
        return false
    }

    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        if isShuttingDown {
            return .terminateNow
        }
        isShuttingDown = true
        stopReadinessPolling()
        openMenuItem?.isEnabled = false
        quitMenuItem?.isEnabled = false

        guard let process = backendProcess, process.isRunning else {
            return .terminateNow
        }

        awaitingTerminateReply = true
        process.terminate()

        let pid = process.processIdentifier
        killTimer = Timer.scheduledTimer(withTimeInterval: shutdownTimeout, repeats: false) { [weak self] _ in
            guard let self = self else { return }
            if let current = self.backendProcess, current.isRunning {
                kill(pid, SIGKILL)
            }
        }
        return .terminateLater
    }

    private func setupMenuBar() {
        let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
        if let button = item.button {
            if let image = Bundle.main.image(forResource: NSImage.Name("menubarTemplate")) {
                image.isTemplate = true
                button.image = image
            } else {
                button.title = "RS"
            }
            button.toolTip = "Rename Studio"
        }

        let openTitle = isChineseLocale ? "打开 WebUI" : "Open WebUI"
        let quitTitle = isChineseLocale ? "退出" : "Quit"

        let menu = NSMenu()
        let openItem = NSMenuItem(title: openTitle, action: #selector(openWebUI), keyEquivalent: "")
        openItem.target = self
        menu.addItem(openItem)

        menu.addItem(NSMenuItem.separator())

        let quitItem = NSMenuItem(title: quitTitle, action: #selector(quitApp), keyEquivalent: "")
        quitItem.target = self
        menu.addItem(quitItem)

        item.menu = menu
        statusItem = item
        openMenuItem = openItem
        quitMenuItem = quitItem
    }

    private func startBackend() {
        guard let executableURL = Bundle.main.executableURL else {
            presentStartupErrorAndTerminate(reason: HostStartupError.missingBackendBinary("rename-studio").localizedDescription)
            return
        }
        let backendURL = executableURL.deletingLastPathComponent().appendingPathComponent("rename-studio")
        guard FileManager.default.isExecutableFile(atPath: backendURL.path) else {
            presentStartupErrorAndTerminate(reason: HostStartupError.missingBackendBinary(backendURL.path).localizedDescription)
            return
        }

        let dataDir: URL
        switch resolveDataDirectory() {
        case .success(let resolved):
            dataDir = resolved
        case .failure(let error):
            presentStartupErrorAndTerminate(reason: error.localizedDescription)
            return
        }
        dataDirURL = dataDir

        let process = Process()
        let inPipe = Pipe()
        let errPipe = Pipe()
        let collector = BoundedStderrCollector()

        process.executableURL = backendURL
        process.arguments = [
            "--no-browser",
            "--exit-on-stdin-eof",
            "--data-dir",
            dataDir.path,
        ]
        process.standardInput = inPipe
        // Business and diagnostic logs are written to app.log; discard stdout to avoid 64KB pipe stalls,
        // and continuously drain stderr into a bounded buffer for startup error reporting.
        process.standardOutput = FileHandle.nullDevice
        process.standardError = errPipe

        errPipe.fileHandleForReading.readabilityHandler = { handle in
            let chunk = handle.availableData
            if chunk.isEmpty {
                handle.readabilityHandler = nil
                return
            }
            collector.append(chunk)
        }

        process.terminationHandler = { [weak self] terminated in
            DispatchQueue.main.async {
                self?.handleBackendTermination(terminated)
            }
        }

        do {
            try process.run()
        } catch {
            errPipe.fileHandleForReading.readabilityHandler = nil
            try? errPipe.fileHandleForReading.close()
            try? errPipe.fileHandleForWriting.close()
            presentStartupErrorAndTerminate(reason: error.localizedDescription)
            return
        }

        // Close the parent's copy of the write end so EOF is delivered immediately when the child exits.
        try? errPipe.fileHandleForWriting.close()

        backendProcess = process
        stdinPipe = inPipe
        stderrPipe = errPipe
        stderrCollector = collector
        startReadinessPolling()
    }

    private func resolveDataDirectory() -> Result<URL, Error> {
        let fm = FileManager.default
        let targetDir: URL
        if let rawOverride = ProcessInfo.processInfo.environment["RENAME_STUDIO_DATA_DIR"]?.trimmingCharacters(in: .whitespacesAndNewlines),
           !rawOverride.isEmpty {
            targetDir = URL(fileURLWithPath: rawOverride, isDirectory: true)
        } else {
            do {
                let appSupport = try fm.url(
                    for: .applicationSupportDirectory,
                    in: .userDomainMask,
                    appropriateFor: nil,
                    create: true
                )
                targetDir = appSupport.appendingPathComponent("Rename Studio", isDirectory: true)
            } catch {
                return .failure(error)
            }
        }

        do {
            try fm.createDirectory(at: targetDir, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
            return .success(targetDir)
        } catch {
            return .failure(error)
        }
    }

    private func startReadinessPolling() {
        readinessDeadline = Date().addingTimeInterval(readinessTimeout)
        readinessTimer = Timer.scheduledTimer(withTimeInterval: readinessPollInterval, repeats: true) { [weak self] _ in
            self?.pollBackendReadiness()
        }
        pollBackendReadiness()
    }

    private func stopReadinessPolling() {
        readinessTimer?.invalidate()
        readinessTimer = nil
    }

    private func pollBackendReadiness() {
        guard !isShuttingDown, let process = backendProcess, process.isRunning else {
            stopReadinessPolling()
            return
        }
        if let deadline = readinessDeadline, Date() > deadline {
            stopReadinessPolling()
            isShuttingDown = true
            let capturedReason = drainStderrReason(waitForEOF: false)
            stopBackendForStartupFailure()
            let fallback = isChineseLocale
                ? "后端服务在 15 秒内未就绪。"
                : "The backend service did not become ready within 15 seconds."
            presentStartupErrorAndTerminate(reason: capturedReason ?? fallback)
            return
        }
        if probeInFlight {
            return
        }
        guard let session = readOwnedSessionRecord(expectedPID: process.processIdentifier) else {
            return
        }

        probeInFlight = true
        let task = localSession.dataTask(with: healthURL) { [weak self] _, response, error in
            DispatchQueue.main.async {
                guard let self = self else { return }
                self.probeInFlight = false
                guard !self.isShuttingDown, error == nil, let http = response as? HTTPURLResponse else {
                    return
                }
                let headerInstance = http.value(forHTTPHeaderField: "X-Rename-Studio-Instance")
                if http.statusCode == 200 && headerInstance == session.instanceID {
                    self.stopReadinessPolling()
                    self.hasOpenedInitialBrowser = true
                    self.openWebUI()
                }
            }
        }
        task.resume()
    }

    private func readOwnedSessionRecord(expectedPID: Int32) -> SessionRecord? {
        guard let dataDirURL = dataDirURL else {
            return nil
        }
        let sessionURL = dataDirURL
            .appendingPathComponent(".runtime", isDirectory: true)
            .appendingPathComponent("session.json", isDirectory: false)
        guard let data = try? Data(contentsOf: sessionURL),
              let record = try? JSONDecoder().decode(SessionRecord.self, from: data),
              record.pid == expectedPID,
              !record.instanceID.isEmpty else {
            return nil
        }
        return record
    }

    private func handleBackendTermination(_ terminated: Process) {
        stopReadinessPolling()
        killTimer?.invalidate()
        killTimer = nil
        let capturedReason = drainStderrReason(waitForEOF: true)
        backendProcess = nil
        stdinPipe = nil

        if awaitingTerminateReply {
            awaitingTerminateReply = false
            NSApp.reply(toApplicationShouldTerminate: true)
            return
        }
        if isShuttingDown {
            return
        }

        if !hasOpenedInitialBrowser {
            if terminated.terminationReason == .exit && terminated.terminationStatus == 0 {
                openWebUI()
                terminateImmediately()
                return
            }
            let reason = capturedReason ?? fallbackTerminationReason(terminated)
            presentStartupErrorAndTerminate(reason: reason)
            return
        }

        terminateImmediately()
    }

    private func drainStderrReason(waitForEOF: Bool) -> String? {
        let pipe = stderrPipe
        let collector = stderrCollector
        stderrPipe = nil
        stderrCollector = nil

        if let readHandle = pipe?.fileHandleForReading {
            readHandle.readabilityHandler = nil
            if waitForEOF, let remaining = try? readHandle.readToEnd(), !remaining.isEmpty {
                collector?.append(remaining)
            }
            try? readHandle.close()
        }

        guard let rawText = collector?.snapshotText() else {
            return nil
        }
        return extractStartupErrorReason(from: rawText)
    }

    private func extractStartupErrorReason(from text: String) -> String? {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else {
            return nil
        }

        let lines = trimmed
            .components(separatedBy: .newlines)
            .map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { !$0.isEmpty }

        var selected = trimmed
        for line in lines.reversed() {
            if line.hasPrefix("Rename Studio:") {
                let withoutPrefix = String(line.dropFirst("Rename Studio:".count))
                    .trimmingCharacters(in: .whitespacesAndNewlines)
                if !withoutPrefix.isEmpty {
                    selected = withoutPrefix
                    break
                }
            }
        }

        if selected.count > maxReasonLength {
            let endIndex = selected.index(selected.startIndex, offsetBy: maxReasonLength)
            return String(selected[..<endIndex]) + "..."
        }
        return selected
    }

    private func fallbackTerminationReason(_ terminated: Process) -> String {
        switch terminated.terminationReason {
        case .exit:
            return isChineseLocale
                ? "后端进程异常退出（退出码：\(terminated.terminationStatus)）。"
                : "Backend process exited unexpectedly (exit code: \(terminated.terminationStatus))."
        case .uncaughtSignal:
            return isChineseLocale
                ? "后端进程被信号终止（信号：\(terminated.terminationStatus)）。"
                : "Backend process terminated by signal (\(terminated.terminationStatus))."
        @unknown default:
            return isChineseLocale
                ? "后端进程异常退出。"
                : "Backend process exited unexpectedly."
        }
    }

    private func stopBackendForStartupFailure() {
        stdinPipe = nil
        if let process = backendProcess, process.isRunning {
            process.terminate()
        }
    }

    private func presentStartupErrorAndTerminate(reason: String) {
        if hasPresentedStartupError {
            terminateImmediately()
            return
        }
        hasPresentedStartupError = true
        isShuttingDown = true
        stopReadinessPolling()
        openMenuItem?.isEnabled = false
        quitMenuItem?.isEnabled = false

        let suppressDialog = ProcessInfo.processInfo.environment["RENAME_STUDIO_SUPPRESS_ERROR_DIALOG"] == "1"
        if !suppressDialog {
            let isChinese = isChineseLocale
            let title = isChinese ? "Rename Studio 启动失败" : "Rename Studio Failed to Start"
            let guidance = isChinese
                ? "请检查端口 8000 是否被其他程序占用，或确认配置文件有效后重试。"
                : "Check whether port 8000 is in use by another program or verify your configuration, then try again."
            let okTitle = isChinese ? "好" : "OK"
            let openLogsTitle = isChinese ? "打开日志目录" : "Open Log Folder"

            let logDirURL = dataDirURL?
                .appendingPathComponent(".runtime", isDirectory: true)
                .appendingPathComponent("logs", isDirectory: true)

            let cleanReason = reason.trimmingCharacters(in: .whitespacesAndNewlines)
            let body = cleanReason.isEmpty ? guidance : "\(guidance)\n\n\(cleanReason)"

            let alert = NSAlert()
            alert.alertStyle = .critical
            alert.messageText = title
            alert.informativeText = body
            alert.addButton(withTitle: okTitle)

            var canOpenLogDir = false
            if let logDirURL = logDirURL {
                var isDirectory: ObjCBool = false
                if FileManager.default.fileExists(atPath: logDirURL.path, isDirectory: &isDirectory),
                   isDirectory.boolValue {
                    alert.addButton(withTitle: openLogsTitle)
                    canOpenLogDir = true
                }
            }

            NSApp.activate(ignoringOtherApps: true)
            let response = alert.runModal()
            if canOpenLogDir, response == .alertSecondButtonReturn, let logDirURL = logDirURL {
                NSWorkspace.shared.open(logDirURL)
            }
        }

        if let process = backendProcess, process.isRunning {
            kill(process.processIdentifier, SIGKILL)
        }
        terminateImmediately()
    }

    private func terminateImmediately() {
        isShuttingDown = true
        stopReadinessPolling()
        killTimer?.invalidate()
        killTimer = nil
        NSApp.terminate(nil)
    }

    @objc private func openWebUI() {
        NSWorkspace.shared.open(webUIURL)
    }

    @objc private func quitApp() {
        NSApp.terminate(nil)
    }
}

private let app = NSApplication.shared
private let delegate = AppDelegate()
app.delegate = delegate
app.setActivationPolicy(.accessory)
app.run()
