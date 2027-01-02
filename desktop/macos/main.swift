import AppKit

// The menu bar app. Everything it does is in App.swift, which the tests
// (tests/main.swift) compile in place of this file.
MainActor.assumeIsolated {
    let app = NSApplication.shared
    let controller = AppController(locator: BinaryLocator())
    app.delegate = controller
    app.setActivationPolicy(.accessory)
    withExtendedLifetime(controller) { app.run() }
}
