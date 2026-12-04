import AppKit
import Sparkle
import SwiftUI

@MainActor
final class ApplicationUpdates: ObservableObject {
  @Published private(set) var canCheck = false
  @Published private(set) var automaticallyChecks = false
  private let controller: SPUStandardUpdaterController?

  var isConfigured: Bool { controller != nil }

  init() {
    // Fixture runs and local builds without a release key never contact the production feed.
    guard !CommandLine.arguments.contains("--fixture"),
          let key = Bundle.main.object(forInfoDictionaryKey: "SUPublicEDKey") as? String,
          Data(base64Encoded: key)?.count == 32 else {
      controller = nil
      return
    }
    let controller = SPUStandardUpdaterController(
      startingUpdater: false, updaterDelegate: nil, userDriverDelegate: nil)
    self.controller = controller
    controller.updater.publisher(for: \.canCheckForUpdates).assign(to: &$canCheck)
    controller.updater.publisher(for: \.automaticallyChecksForUpdates).assign(to: &$automaticallyChecks)
  }

  func start() { controller?.startUpdater() }
  func check() { controller?.checkForUpdates(nil) }

  func setAutomaticChecks(_ enabled: Bool) {
    controller?.updater.automaticallyChecksForUpdates = enabled
  }
}

@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate {
  let library = Library()

  let updates = ApplicationUpdates()

  func applicationDidFinishLaunching(_ notification: Notification) {
    library.connect()
    updates.start()
  }

  func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
    library.helper.shutdown { sender.reply(toApplicationShouldTerminate: true) }
      ? .terminateLater : .terminateNow
  }
}

extension Notification.Name {
  static let focusSearch = Notification.Name("FocusSearch")
}

private struct LibraryCommands: Commands {
  @ObservedObject var updates: ApplicationUpdates
  @Environment(\.openWindow) private var openWindow
  var body: some Commands {
    CommandGroup(after: .appInfo) {
      if updates.isConfigured {
        Button("Проверить обновления…") { updates.check() }.disabled(!updates.canCheck)
      }
    }
    CommandGroup(after: .textEditing) {
      Button("Найти книгу") {
        openWindow(id: "library")
        DispatchQueue.main.async {
          NotificationCenter.default.post(name: .focusSearch, object: nil)
        }
      }.keyboardShortcut("f", modifiers: .command)
    }
  }
}

@main
struct PhonotekaApp: App {
  @NSApplicationDelegateAdaptor(AppDelegate.self) private var delegate

  var body: some Scene {
    Window(SearchWindow.windowTitle, id: "library") {
      SearchWindow(library: delegate.library)
    }
    .defaultSize(width: 940, height: 610)
    .commands { LibraryCommands(updates: delegate.updates) }
    Settings { SettingsWindow(library: delegate.library, updates: delegate.updates) }
  }
}
