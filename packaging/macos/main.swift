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

private final class AppDelegate: NSObject, NSApplicationDelegate {
    private let webUIURL = URL(string: "http://localhost:8000")!
    private let healthURL = URL(string: "http://127.0.0.1:8000/api/health")!
    private let readinessPollInterval: TimeInterval = 0.1
    private let readinessTimeout: TimeInterval = 15.0
    private let shutdownTimeout: TimeInterval = 15.0

    private var statusItem: NSStatusItem?
    private var openMenuItem: NSMenuItem?
    private var quitMenuItem: NSMenuItem?

    private var backendProcess: Process?
    // Keep the write end open so the Go backend receives EOF if this host crashes or is killed.
    private var stdinPipe: Pipe?
    private var dataDirURL: URL?

    private var readinessDeadline: Date?
    private var readinessTimer: Timer?
    private var killTimer: Timer?
    private var probeInFlight = false
    private var hasOpenedInitialBrowser = false
    private var isShuttingDown = false
    private var awaitingTerminateReply = false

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

        let isChinese = Locale.preferredLanguages.first?.lowercased().hasPrefix("zh") == true
        let openTitle = isChinese ? "打开 WebUI" : "Open WebUI"
        let quitTitle = isChinese ? "退出" : "Quit"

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
            terminateImmediately()
            return
        }
        let backendURL = executableURL.deletingLastPathComponent().appendingPathComponent("rename-studio")
        guard FileManager.default.isExecutableFile(atPath: backendURL.path),
              let dataDir = resolveDataDirectory() else {
            terminateImmediately()
            return
        }
        dataDirURL = dataDir

        let process = Process()
        let pipe = Pipe()
        process.executableURL = backendURL
        process.arguments = [
            "--no-browser",
            "--exit-on-stdin-eof",
            "--data-dir",
            dataDir.path,
        ]
        process.standardInput = pipe
        // Business and diagnostic logs are written to app.log; discard stdio to avoid 64KB pipe stalls.
        process.standardOutput = FileHandle.nullDevice
        process.standardError = FileHandle.nullDevice
        process.terminationHandler = { [weak self] terminated in
            DispatchQueue.main.async {
                self?.handleBackendTermination(terminated)
            }
        }

        do {
            try process.run()
        } catch {
            terminateImmediately()
            return
        }

        backendProcess = process
        stdinPipe = pipe
        startReadinessPolling()
    }

    private func resolveDataDirectory() -> URL? {
        let fm = FileManager.default
        let targetDir: URL
        if let rawOverride = ProcessInfo.processInfo.environment["RENAME_STUDIO_DATA_DIR"]?.trimmingCharacters(in: .whitespacesAndNewlines),
           !rawOverride.isEmpty {
            targetDir = URL(fileURLWithPath: rawOverride, isDirectory: true)
        } else {
            guard let appSupport = try? fm.url(
                for: .applicationSupportDirectory,
                in: .userDomainMask,
                appropriateFor: nil,
                create: true
            ) else {
                return nil
            }
            targetDir = appSupport.appendingPathComponent("Rename Studio", isDirectory: true)
        }

        do {
            try fm.createDirectory(at: targetDir, withIntermediateDirectories: true, attributes: [.posixPermissions: 0o700])
            return targetDir
        } catch {
            return nil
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
            NSApp.terminate(nil)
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

        if !hasOpenedInitialBrowser && terminated.terminationStatus == 0 {
            openWebUI()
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
