import AppKit
import WebKit

// Tests for Watchdeck.app, compiled with App.swift in place of the app's
// main.swift. Run by scripts/test-app.sh, which builds a fixture home, puts a
// real watchdeck program in it and sets HOME and the XDG dirs to it.
//
//   app-tests <snapshot dir>
//
// Prints one line per check and exits 1 on the first failure.

func check(_ ok: Bool, _ what: String) {
    print((ok ? "ok: " : "FAIL: ") + what)
    fflush(stdout)
    if !ok { exit(1) }
}

// MARK: Without a dashboard

func testParsing() {
    func counts(_ s: String) -> Counts? { Counts(json: Data(s.utf8)) }
    check(counts(#"{"running":true,"needs":3,"live":2}"#) == Counts(running: true, needs: 3, live: 2), "counts are read")
    check(counts(#"{"running":true,"needs":3,"live":2}"#)?.badge == 3, "without a waiting count the badge is Needs you")
    check(counts(#"{"running":true,"needs":3,"live":2,"waiting":1}"#)?.badge == 1, "with one the badge is the sessions waiting")
    check(counts(#"{"running":true,"needs":3,"live":2,"waiting":0}"#)?.badge == 0, "no session waiting shows no badge")
    check(counts(#"{"running":false}"#)?.badge == 0, "a stopped dashboard shows no badge")
    check(counts("") == nil && counts("[]") == nil && counts(#"{"needs":1}"#) == nil, "anything else is not a count")

    let good = "http://127.0.0.1:4567/#t=abc_-1"
    check(launchURL(from: good + "\n")?.absoluteString == good, "the launch link is read")
    for bad in ["", "error: x", "http://127.0.0.1:4567/", "http://127.0.0.1/#t=a", "https://127.0.0.1:1/#t=a",
                "http://localhost:1/#t=a", "http://127.0.0.1.example.com:1/#t=a", "http://a@127.0.0.1:1/#t=a",
                "http://127.0.0.1:1/x#t=a", "file:///etc/hosts#t=a", good + "\n" + good] {
        check(launchURL(from: bad) == nil, "not a launch link: \(bad.replacingOccurrences(of: "\n", with: "\\n"))")
    }

    let dash = URL(string: good)
    func go(_ s: String, _ clicked: Bool) -> Navigation { decide(URL(string: s), dashboard: dash, clicked: clicked) }
    check(go("http://127.0.0.1:4567/#/rules", true) == .allow, "the dashboard's own pages load")
    check(go("http://127.0.0.1:4568/", false) == .refuse, "another local port does not")
    check(go("https://github.com/x", true) == .openInBrowser, "a clicked link to a web site opens in the browser")
    check(go("https://github.com/x", false) == .refuse, "a page cannot send itself to a web site")
    for s in ["file:///etc/passwd", "javascript:alert(1)", "x-other-app://x", "data:text/html,x"] {
        check(go(s, true) == .refuse, "refused: \(s)")
    }

    let none = UserDefaults(suiteName: "watchdeck-app-tests")!
    none.removePersistentDomain(forName: "watchdeck-app-tests")
    check(BinaryLocator(home: "/nonexistent", defaults: none, systemDirs: []).find() == nil, "no program is found where there is none")
    none.set("/etc", forKey: BinaryLocator.chosenKey)
    check(BinaryLocator(home: "/nonexistent", defaults: none, systemDirs: []).find() == nil, "a chosen directory is not a program")
    none.set("/bin/ls", forKey: BinaryLocator.chosenKey)
    check(BinaryLocator(home: "/nonexistent", defaults: none, systemDirs: []).find()?.path == "/bin/ls", "a chosen program is used")
    none.removePersistentDomain(forName: "watchdeck-app-tests")
}

@MainActor func testWords() {
    let l = AppController.lines
    check(l(.counts(Counts(running: true))) == ["Nothing needs you", "No live sessions"], "words for zero")
    check(l(.counts(Counts(running: true, needs: 1, live: 1, waiting: 1))) ==
        ["1 session is waiting for you", "1 thing needs you", "1 live session"], "words for one")
    check(l(.counts(Counts(running: true, needs: 2, live: 3, waiting: 4))) ==
        ["4 sessions are waiting for you", "2 things need you", "3 live sessions"], "words for several")
}

// MARK: With a real dashboard

func until(_ what: String, seconds: Double = 20, _ ok: @MainActor () async -> Bool) async {
    let end = Date().addingTimeInterval(seconds)
    while Date() < end {
        if await ok() { check(true, what); return }
        try? await Task.sleep(nanoseconds: 100_000_000)
    }
    check(false, what)
}

func run(_ bin: URL, _ args: String...) async -> RunResult {
    await withCheckedContinuation { c in runProgram(bin, args) { c.resume(returning: $0) } }
}

@MainActor func text(_ w: DashboardWindow) async -> String {
    guard let v = w.web else { return "" }
    return (try? await v.evaluateJavaScript("document.body.innerText") as? String) ?? ""
}

@MainActor func js(_ w: DashboardWindow, _ s: String) async -> String {
    guard let v = w.web else { return "" }
    return (try? await v.evaluateJavaScript(s)).map { "\($0)" } ?? ""
}

@MainActor func testDashboard(_ c: AppController, snapshots: URL) async {
    guard let bin = c.locator.find() else { check(false, "the fixture home has a watchdeck program"); return }
    c.start()
    await until("the app starts the dashboard and counts") { if case .counts = c.state { return true } else { return false } }
    let printed = Counts(json: Data((await run(bin, "ui", "--counts")).out.utf8))
    guard case .counts(let shown) = c.state else { return }
    check(shown.needs > 0 && shown == printed, "the numbers are the program's: \(shown)")
    check(c.statusItem.button?.title == " \(shown.badge)", "the menu bar shows \(shown.badge)")

    let menu = c.statusItem.menu!
    c.menuNeedsUpdate(menu)
    print("    menu: " + menu.items.map { $0.isSeparatorItem ? "|" : $0.title }.joined(separator: " · "))
    check(menu.items.contains { $0.title == "Open Dashboard" && $0.isEnabled }, "the menu opens the dashboard")

    let w = c.dashboard
    w.open()
    await until("the window loads the dashboard") { w.ready }
    await until("Home says what needs you") { await text(w).contains("Needs you") }
    check(await js(w, "location.href").contains("t=") == false, "the token is gone from the address")
    // The heading is there before the page has fetched the list.
    await until("Home shows the same number: \(shown.needs)") {
        await js(w, "document.querySelector('.count-pill')?.textContent ?? ''") == "\(shown.needs)"
    }
    try? await Task.sleep(nanoseconds: 1_000_000_000)
    if let img = try? await w.web?.takeSnapshot(configuration: nil), let t = img.tiffRepresentation,
       let png = NSBitmapImageRep(data: t)?.representation(using: .png, properties: [:]) {
        try? png.write(to: snapshots.appendingPathComponent("window.png"))
    }

    let before = w.web
    c.openSessions()
    await until("a menu line goes to its page") { await js(w, "location.hash").hasPrefix("#/sessions") }
    check(w.web === before, "without loading the dashboard again")

    _ = await js(w, "location.href = 'https://example.com/'; 1")
    try? await Task.sleep(nanoseconds: 1_000_000_000)
    check(w.web?.url?.host == "127.0.0.1", "the page cannot leave the dashboard")

    w.window?.performClose(nil)
    await until("closing the window frees the web view") { w.web == nil && w.window == nil }

    _ = await run(bin, "ui", "--stop")
    await until("a dashboard the person stopped is shown as stopped") { c.state == .stopped }
    check(c.statusItem.button?.title == "", "with no number")
    try? await Task.sleep(nanoseconds: 6_000_000_000)
    check(c.state == .stopped, "and stays stopped")

    w.open()
    await until("opening the window starts it again") { w.ready }
    await until("and the count is back") { c.state == .counts(shown) }
    w.window?.performClose(nil)
    _ = await run(bin, "ui", "--stop")
}

@MainActor func testMissing() async {
    let none = UserDefaults(suiteName: "watchdeck-app-tests")!
    let c = AppController(locator: BinaryLocator(home: "/nonexistent", defaults: none, systemDirs: []))
    c.start()
    check(c.state == .missing, "a Mac without the program says so")
    c.menuNeedsUpdate(c.statusItem.menu!)
    check(c.statusItem.menu!.items.contains { $0.title == "How to Install It…" }, "and the menu says how to install it")
    c.dashboard.open()
    check(c.dashboard.problem != nil && c.dashboard.web == nil, "and the window does too")
    c.dashboard.window?.performClose(nil)
    NSStatusBar.system.removeStatusItem(c.statusItem)
}

testParsing()
MainActor.assumeIsolated {
    testWords()
    let app = NSApplication.shared
    app.setActivationPolicy(.accessory)
    let dir = URL(fileURLWithPath: CommandLine.arguments.count > 1 ? CommandLine.arguments[1] : NSTemporaryDirectory())
    Task { @MainActor in
        await testMissing()
        let c = AppController(locator: BinaryLocator(systemDirs: []))
        await testDashboard(c, snapshots: dir)
        print("PASS")
        exit(0)
    }
    app.run()
}
