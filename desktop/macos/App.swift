import AppKit
import ServiceManagement
import WebKit

// Watchdeck.app: the dashboard in a window, and how many things need you in
// the menu bar. It is a front for the watchdeck program and has no logic of
// its own about sessions, rules or tokens:
//
//   watchdeck ui --ensure   starts the dashboard when none runs
//   watchdeck ui --counts   the numbers, as JSON, every few seconds
//   watchdeck ui --detach   the launch link, when the window opens
//
// The launch link carries the dashboard's token. It goes from the program's
// stdout into the web view and nowhere else: not to a log, a default or the
// pasteboard. The app opens no connection itself; the web view may load the
// dashboard's own origin on 127.0.0.1 and nothing else.

// MARK: - What the program says

/// One line of `watchdeck ui --counts`. `waiting` is absent when the
/// dashboard does not count sessions that wait for the person.
struct Counts: Equatable {
    var running: Bool
    var needs = 0
    var live = 0
    var waiting: Int?

    init(running: Bool, needs: Int = 0, live: Int = 0, waiting: Int? = nil) {
        self.running = running
        self.needs = needs
        self.live = live
        self.waiting = waiting
    }

    init?(json: Data) {
        guard let o = try? JSONSerialization.jsonObject(with: json) as? [String: Any],
              let running = o["running"] as? Bool else { return nil }
        self.running = running
        needs = max(0, o["needs"] as? Int ?? 0)
        live = max(0, o["live"] as? Int ?? 0)
        waiting = (o["waiting"] as? Int).map { max(0, $0) }
    }

    /// The number beside the icon: sessions waiting when they are counted,
    /// else the Needs you count.
    var badge: Int { running ? (waiting ?? needs) : 0 }
}

/// What the menu shows.
enum AppState: Equatable {
    case starting
    case missing // no watchdeck program found
    case outdated // it runs, but does not know --counts
    case stopped // no dashboard runs
    case failed(String)
    case counts(Counts)

    var badge: Int {
        if case .counts(let c) = self { return c.badge }
        return 0
    }
}

/// The launch link `watchdeck ui --detach` prints, or nil for anything that
/// is not http://127.0.0.1:<port>/#t=<token>.
func launchURL(from output: String) -> URL? {
    let line = output.trimmingCharacters(in: .whitespacesAndNewlines)
    guard !line.contains("\n"), let u = URLComponents(string: line),
          u.scheme == "http", u.host == "127.0.0.1", u.port != nil,
          u.user == nil, u.password == nil, u.path == "/", u.query == nil,
          let f = u.fragment, f.hasPrefix("t="), f.count > 2 else { return nil }
    return u.url
}

enum Navigation: Equatable { case allow, openInBrowser, refuse }

/// Where the web view may go: the dashboard's own origin. A link the person
/// clicks to another web site opens in their browser; anything else is
/// refused.
func decide(_ url: URL?, dashboard: URL?, clicked: Bool) -> Navigation {
    guard let url, let scheme = url.scheme?.lowercased() else { return .refuse }
    if let d = dashboard, scheme == "http", url.host == d.host, url.port == d.port,
       url.user == nil, url.password == nil { return .allow }
    if clicked, scheme == "https" || scheme == "http" { return .openInBrowser }
    return .refuse
}

// MARK: - Running it

/// Finds the watchdeck program. An app started from the Finder has no shell
/// PATH, so these are the places the installer, Homebrew and a build from
/// source use; the person can choose another file.
struct BinaryLocator {
    static let chosenKey = "watchdeckPath"
    var home = ProcessInfo.processInfo.environment["HOME"] ?? NSHomeDirectory()
    var defaults = UserDefaults.standard
    var systemDirs = ["/opt/homebrew/bin", "/usr/local/bin"]

    func find() -> URL? {
        var paths: [String] = []
        if let chosen = defaults.string(forKey: Self.chosenKey) { paths.append(chosen) }
        paths.append(home + "/.local/share/watchdeck/bin/watchdeck")
        paths.append(home + "/.local/bin/watchdeck")
        paths += systemDirs.map { $0 + "/watchdeck" }
        return paths.first(where: Self.runnable).map { URL(fileURLWithPath: $0) }
    }

    static func runnable(_ path: String) -> Bool {
        var dir: ObjCBool = false
        return path.hasPrefix("/") && FileManager.default.fileExists(atPath: path, isDirectory: &dir)
            && !dir.boolValue && FileManager.default.isExecutableFile(atPath: path)
    }
}

struct RunResult {
    var code: Int32
    var out: String
    var err: String

    /// The first line of stderr, for the person.
    var reason: String {
        let line = err.split(separator: "\n").first.map(String.init) ?? ""
        return line.isEmpty ? "watchdeck exited with \(code)" : String(line.prefix(200))
    }
}

/// Runs the program off the main thread and answers on it. A run that takes
/// longer than `timeout` is ended and answers like any other failure.
func runProgram(_ binary: URL, _ args: [String], timeout: TimeInterval = 15,
                done: @escaping @MainActor (RunResult) -> Void) {
    DispatchQueue.global(qos: .utility).async {
        let p = Process()
        p.executableURL = binary
        p.arguments = args
        p.currentDirectoryURL = URL(fileURLWithPath: "/")
        let out = Pipe(), err = Pipe()
        p.standardInput = FileHandle.nullDevice
        p.standardOutput = out
        p.standardError = err
        var r: RunResult
        do {
            try p.run()
            let killer = DispatchWorkItem { if p.isRunning { p.terminate() } }
            DispatchQueue.global().asyncAfter(deadline: .now() + timeout, execute: killer)
            // Two pipes, so neither can fill up and stall the program.
            var errData = Data()
            let g = DispatchGroup()
            DispatchQueue.global().async(group: g) { errData = err.fileHandleForReading.readDataToEndOfFile() }
            let outData = out.fileHandleForReading.readDataToEndOfFile()
            g.wait()
            p.waitUntilExit()
            killer.cancel()
            r = RunResult(code: p.terminationStatus, out: String(decoding: outData, as: UTF8.self),
                          err: String(decoding: errData, as: UTF8.self))
            if p.terminationReason == .uncaughtSignal { r = RunResult(code: -1, out: "", err: "watchdeck did not answer") }
        } catch {
            r = RunResult(code: -1, out: "", err: error.localizedDescription)
        }
        let result = r
        DispatchQueue.main.async { MainActor.assumeIsolated { done(result) } }
    }
}

// MARK: - The app

@MainActor
final class AppController: NSObject, NSApplicationDelegate, NSMenuDelegate {
    static let installPage = URL(string: "https://github.com/Panda-Taps-LLC/watchdeck#install")!
    static let pollEvery: TimeInterval = 5

    let locator: BinaryLocator
    private(set) var state: AppState = .starting { didSet { if state != oldValue { showState() } } }
    private(set) var statusItem: NSStatusItem!
    private(set) lazy var dashboard = DashboardWindow(controller: self)
    private var timer: Timer?
    private var polling = false
    private var failures = 0

    init(locator: BinaryLocator) {
        self.locator = locator
        super.init()
    }

    func applicationDidFinishLaunching(_: Notification) {
        // Read now: the event is gone once this returns.
        let e = NSAppleEventManager.shared().currentAppleEvent
        let atLogin = e?.eventID == AEEventID(kAEOpenApplication)
            && e?.paramDescriptor(forKeyword: AEKeyword(keyAEPropData))?.enumCodeValue == OSType(keyAELaunchedAsLogInItem)
        start()
        if !atLogin { dashboard.open() }
    }

    func applicationShouldHandleReopen(_: NSApplication, hasVisibleWindows _: Bool) -> Bool {
        dashboard.open()
        return false
    }

    func applicationShouldTerminateAfterLastWindowClosed(_: NSApplication) -> Bool { false }

    func start() {
        NSApp.mainMenu = makeMainMenu()
        statusItem = NSStatusBar.system.statusItem(withLength: NSStatusItem.variableLength)
        statusItem.button?.image = shieldImage()
        statusItem.button?.imagePosition = .imageLeading
        let menu = NSMenu()
        menu.delegate = self
        menu.autoenablesItems = false
        statusItem.menu = menu
        showState()
        ensureDashboard()
        let t = Timer(timeInterval: Self.pollEvery, repeats: true) { [weak self] _ in
            MainActor.assumeIsolated { self?.poll() }
        }
        t.tolerance = Self.pollEvery / 4
        RunLoop.main.add(t, forMode: .common) // also while the menu is open
        timer = t
    }

    /// Starts the dashboard when none runs, then counts. Only at launch and
    /// when the person asks: a dashboard they stopped stays stopped.
    func ensureDashboard() {
        guard let bin = locator.find() else { state = .missing; return }
        runProgram(bin, ["ui", "--ensure"]) { [weak self] r in
            guard let self else { return }
            if r.code != 0 { self.state = .failed(r.reason); return }
            self.poll()
        }
    }

    func poll() {
        guard !polling else { return }
        guard let bin = locator.find() else { state = .missing; return }
        polling = true
        runProgram(bin, ["ui", "--counts"]) { [weak self] r in
            guard let self else { return }
            self.polling = false
            if r.code == 0, let c = Counts(json: Data(r.out.utf8)) {
                self.failures = 0
                self.state = c.running ? .counts(c) : .stopped
            } else if r.code == 3 {
                self.state = .outdated
            } else {
                // A dashboard that is starting or busy misses one; say so
                // only when it lasts.
                self.failures += 1
                if self.failures >= 3 { self.state = .failed(r.reason) }
            }
        }
    }

    // MARK: The menu bar

    private func showState() {
        guard let b = statusItem?.button else { return }
        b.title = state.badge > 0 ? " \(state.badge)" : ""
        b.font = .monospacedDigitSystemFont(ofSize: NSFont.systemFontSize, weight: .medium)
        if case .counts = state { b.appearsDisabled = false } else { b.appearsDisabled = true }
        let said = Self.lines(state).joined(separator: ", ")
        b.toolTip = said
        b.setAccessibilityLabel("watchdeck: " + said)
    }

    /// The state in words, one menu line each.
    static func lines(_ s: AppState) -> [String] {
        switch s {
        case .starting: return ["Starting…"]
        case .missing: return ["The watchdeck program is not installed"]
        case .outdated: return ["Update watchdeck to see counts here"]
        case .stopped: return ["The dashboard is not running"]
        case .failed(let why): return ["Could not read the dashboard", why]
        case .counts(let c):
            var out: [String] = []
            if let w = c.waiting {
                out.append(w == 0 ? "No session is waiting for you" : w == 1 ? "1 session is waiting for you" : "\(w) sessions are waiting for you")
            }
            out.append(c.needs == 0 ? "Nothing needs you" : c.needs == 1 ? "1 thing needs you" : "\(c.needs) things need you")
            out.append(c.live == 0 ? "No live sessions" : c.live == 1 ? "1 live session" : "\(c.live) live sessions")
            return out
        }
    }

    func menuNeedsUpdate(_ menu: NSMenu) {
        menu.removeAllItems()
        func add(_ title: String, _ action: Selector?, key: String = "") {
            let i = NSMenuItem(title: title, action: action, keyEquivalent: key)
            i.target = self
            i.isEnabled = action != nil
            menu.addItem(i)
        }
        let lines = Self.lines(state)
        if case .counts = state {
            for (n, l) in lines.enumerated() {
                add(l, n == lines.count - 1 ? #selector(openSessions) : #selector(openHome))
            }
        } else {
            for l in lines { add(l, nil) }
        }
        menu.addItem(.separator())
        switch state {
        case .missing:
            add("How to Install It…", #selector(openInstallPage))
            add("Choose the watchdeck Program…", #selector(chooseBinary))
        case .stopped:
            add("Start the Dashboard", #selector(startDashboard))
        default:
            add("Open Dashboard", #selector(openHome), key: "o")
            add("Open in Browser", #selector(openInBrowser))
        }
        menu.addItem(.separator())
        add("Open at Login", #selector(toggleLogin))
        menu.items.last?.state = SMAppService.mainApp.status == .enabled ? .on : .off
        add("Quit Watchdeck", #selector(quit), key: "q")
    }

    @objc func openHome() { dashboard.open(route: "#/") }
    @objc func openSessions() { dashboard.open(route: "#/sessions") }
    @objc func startDashboard() { state = .starting; ensureDashboard() }
    @objc func openInstallPage() { NSWorkspace.shared.open(Self.installPage) }
    @objc func quit() { NSApp.terminate(nil) }

    @objc func openInBrowser() {
        guard let bin = locator.find() else { state = .missing; return }
        runProgram(bin, ["ui", "--ensure", "--open"]) { r in
            if r.code != 0 { Self.warn("The dashboard did not open", r.reason) }
        }
    }

    @objc func chooseBinary() {
        NSApp.activate(ignoringOtherApps: true)
        let p = NSOpenPanel()
        p.message = "Choose the watchdeck program. In a terminal, “command -v watchdeck” prints where it is."
        p.canChooseDirectories = false
        p.treatsFilePackagesAsDirectories = true
        guard p.runModal() == .OK, let url = p.url else { return }
        guard url.lastPathComponent == "watchdeck", BinaryLocator.runnable(url.path) else {
            Self.warn("That is not the watchdeck program", "Choose a file named watchdeck that can be run.")
            return
        }
        locator.defaults.set(url.path, forKey: BinaryLocator.chosenKey)
        startDashboard()
    }

    @objc func toggleLogin() {
        let s = SMAppService.mainApp
        do {
            if s.status == .enabled { try s.unregister() } else { try s.register() }
            if s.status == .requiresApproval { SMAppService.openSystemSettingsLoginItems() }
        } catch {
            Self.warn("The login setting did not change", error.localizedDescription)
        }
    }

    static func warn(_ title: String, _ text: String) {
        NSApp.activate(ignoringOtherApps: true)
        let a = NSAlert()
        a.messageText = title
        a.informativeText = text
        a.runModal()
    }

    /// The dashboard's shield, as a template image the menu bar tints.
    private func shieldImage() -> NSImage {
        let img = NSImage(size: NSSize(width: 17, height: 17), flipped: true) { r in
            let t = NSAffineTransform()
            t.scale(by: r.width / 24)
            t.concat()
            let p = NSBezierPath()
            p.move(to: NSPoint(x: 12, y: 3))
            p.line(to: NSPoint(x: 20, y: 6))
            p.line(to: NSPoint(x: 20, y: 12))
            p.curve(to: NSPoint(x: 12, y: 21), controlPoint1: NSPoint(x: 20, y: 16.5), controlPoint2: NSPoint(x: 16.6, y: 20.2))
            p.curve(to: NSPoint(x: 4, y: 12), controlPoint1: NSPoint(x: 7.4, y: 20.2), controlPoint2: NSPoint(x: 4, y: 16.5))
            p.line(to: NSPoint(x: 4, y: 6))
            p.close()
            p.move(to: NSPoint(x: 9, y: 12))
            p.line(to: NSPoint(x: 11, y: 14))
            p.line(to: NSPoint(x: 15, y: 10))
            p.lineWidth = 2
            p.lineCapStyle = .round
            p.lineJoinStyle = .round
            NSColor.black.setStroke()
            p.stroke()
            return true
        }
        img.isTemplate = true
        return img
    }

    /// Needed for the standard keys (copy, paste, close, reload) in the window.
    private func makeMainMenu() -> NSMenu {
        let main = NSMenu()
        func sub(_ title: String, _ items: [NSMenuItem]) {
            let m = NSMenu(title: title)
            items.forEach(m.addItem)
            let i = NSMenuItem(title: title, action: nil, keyEquivalent: "")
            i.submenu = m
            main.addItem(i)
        }
        func item(_ title: String, _ sel: Selector, _ key: String, _ target: AnyObject? = nil) -> NSMenuItem {
            let i = NSMenuItem(title: title, action: sel, keyEquivalent: key)
            i.target = target
            return i
        }
        sub("Watchdeck", [
            item("About Watchdeck", #selector(NSApplication.orderFrontStandardAboutPanel(_:)), ""),
            .separator(),
            item("Hide Watchdeck", #selector(NSApplication.hide(_:)), "h"),
            item("Quit Watchdeck", #selector(NSApplication.terminate(_:)), "q"),
        ])
        sub("Edit", [
            item("Undo", Selector(("undo:")), "z"),
            item("Redo", Selector(("redo:")), "Z"),
            .separator(),
            item("Cut", #selector(NSText.cut(_:)), "x"),
            item("Copy", #selector(NSText.copy(_:)), "c"),
            item("Paste", #selector(NSText.paste(_:)), "v"),
            item("Select All", #selector(NSText.selectAll(_:)), "a"),
        ])
        sub("View", [item("Reload", #selector(DashboardWindow.reload), "r", dashboard)])
        sub("Window", [
            item("Minimize", #selector(NSWindow.performMiniaturize(_:)), "m"),
            item("Close", #selector(NSWindow.performClose(_:)), "w"),
        ])
        return main
    }
}

// MARK: - The window

/// The dashboard in a window. The web view exists only while the window is
/// open, so a closed window costs no memory and holds no event stream.
@MainActor
final class DashboardWindow: NSObject, NSWindowDelegate, WKNavigationDelegate, WKUIDelegate {
    private unowned let controller: AppController
    private(set) var window: NSWindow?
    private(set) var web: WKWebView?
    private(set) var loaded: URL?
    private(set) var ready = false // the page finished loading
    private(set) var problem: String?
    private var route: String?

    init(controller: AppController) { self.controller = controller }

    /// Brings the window up at route (nil: where it is).
    func open(route: String? = nil) {
        self.route = route
        let w = window ?? makeWindow()
        window = w
        NSApp.setActivationPolicy(.regular) // a Dock icon and menus while it is open
        NSApp.activate(ignoringOtherApps: true)
        w.makeKeyAndOrderFront(nil)
        load()
    }

    @objc func reload() { if window != nil { load(force: true) } }

    /// Asks the program for the launch link (starting the dashboard when
    /// none runs) and loads it, unless that same link is already loaded.
    private func load(force: Bool = false) {
        guard let bin = controller.locator.find() else {
            show(problem: "The watchdeck program is not installed, or is somewhere this app does not look. Use the shield in the menu bar to install it, or to choose where it is.")
            return
        }
        // --ensure first: a dashboard it starts has no idle exit.
        runProgram(bin, ["ui", "--ensure"]) { [weak self] _ in
            runProgram(bin, ["ui", "--detach"]) { r in
                guard let self, self.window != nil else { return }
                guard r.code == 0, let url = launchURL(from: r.out) else {
                    self.show(problem: r.code == 0 ? "The dashboard gave no link to open." : r.reason)
                    return
                }
                self.controller.poll()
                if !force, self.ready, self.loaded == url { self.goToRoute(); return }
                self.show(url)
            }
        }
    }

    private func show(_ url: URL) {
        problem = nil
        ready = false
        loaded = url
        let c = WKWebViewConfiguration()
        c.applicationNameForUserAgent = "WatchdeckApp"
        // A new view each time: the same link again would only change the fragment.
        let v = WKWebView(frame: .zero, configuration: c)
        v.navigationDelegate = self
        v.uiDelegate = self
        v.allowsMagnification = true
        web = v
        window?.contentView = v
        v.load(URLRequest(url: url))
    }

    private func goToRoute() {
        guard let r = route, let web else { return }
        route = nil
        web.callAsyncJavaScript("location.hash = r", arguments: ["r": r], in: nil, in: .page)
    }

    private func show(problem text: String) {
        problem = text
        ready = false
        loaded = nil
        web = nil
        let title = NSTextField(labelWithString: "The dashboard is not available")
        title.font = .boldSystemFont(ofSize: 15)
        let body = NSTextField(wrappingLabelWithString: text)
        body.alignment = .center
        body.textColor = .secondaryLabelColor
        body.preferredMaxLayoutWidth = 420
        let again = NSButton(title: "Try Again", target: self, action: #selector(reload))
        again.keyEquivalent = "\r"
        let s = NSStackView(views: [title, body, again])
        s.orientation = .vertical
        s.spacing = 12
        s.translatesAutoresizingMaskIntoConstraints = false
        let box = NSView()
        box.addSubview(s)
        NSLayoutConstraint.activate([
            s.centerXAnchor.constraint(equalTo: box.centerXAnchor),
            s.centerYAnchor.constraint(equalTo: box.centerYAnchor),
            s.widthAnchor.constraint(lessThanOrEqualTo: box.widthAnchor, constant: -40),
        ])
        window?.contentView = box
    }

    private func makeWindow() -> NSWindow {
        let w = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 1200, height: 800),
                         styleMask: [.titled, .closable, .miniaturizable, .resizable], backing: .buffered, defer: false)
        w.title = "watchdeck"
        w.contentMinSize = NSSize(width: 480, height: 400)
        w.isReleasedWhenClosed = false
        w.delegate = self
        w.center()
        w.setFrameAutosaveName("dashboard")
        return w
    }

    func windowWillClose(_: Notification) {
        web?.stopLoading()
        window?.contentView = nil
        window = nil
        web = nil
        loaded = nil
        ready = false
        NSApp.setActivationPolicy(.accessory)
    }

    // MARK: The web view

    func webView(_: WKWebView, decidePolicyFor a: WKNavigationAction, decisionHandler: @escaping @MainActor (WKNavigationActionPolicy) -> Void) {
        switch decide(a.request.url, dashboard: loaded, clicked: a.navigationType == .linkActivated) {
        case .allow: decisionHandler(a.shouldPerformDownload ? .cancel : .allow)
        case .openInBrowser:
            if let u = a.request.url { NSWorkspace.shared.open(u) }
            decisionHandler(.cancel)
        case .refuse: decisionHandler(.cancel)
        }
    }

    /// A link that asks for a new window: another site goes to the browser,
    /// the dashboard's own pages stay in this one.
    func webView(_ v: WKWebView, createWebViewWith _: WKWebViewConfiguration, for a: WKNavigationAction, windowFeatures _: WKWindowFeatures) -> WKWebView? {
        switch decide(a.request.url, dashboard: loaded, clicked: a.navigationType == .linkActivated) {
        case .allow: v.load(a.request)
        case .openInBrowser: if let u = a.request.url { NSWorkspace.shared.open(u) }
        case .refuse: break
        }
        return nil
    }

    func webView(_ v: WKWebView, didFinish _: WKNavigation!) {
        guard v === web else { return }
        ready = true
        goToRoute()
    }

    func webView(_ v: WKWebView, didFailProvisionalNavigation _: WKNavigation!, withError e: Error) {
        let n = e as NSError
        if n.domain == NSURLErrorDomain && n.code == NSURLErrorCancelled { return }
        if v === web { show(problem: e.localizedDescription) }
    }

    func webViewWebContentProcessDidTerminate(_ v: WKWebView) {
        if v === web { load(force: true) }
    }

    func webView(_: WKWebView, runJavaScriptAlertPanelWithMessage m: String, initiatedByFrame _: WKFrameInfo, completionHandler: @escaping @MainActor () -> Void) {
        let a = NSAlert()
        a.messageText = m
        a.runModal()
        completionHandler()
    }

    func webView(_: WKWebView, runJavaScriptConfirmPanelWithMessage m: String, initiatedByFrame _: WKFrameInfo, completionHandler: @escaping @MainActor (Bool) -> Void) {
        let a = NSAlert()
        a.messageText = m
        a.addButton(withTitle: "OK")
        a.addButton(withTitle: "Cancel")
        completionHandler(a.runModal() == .alertFirstButtonReturn)
    }
}
