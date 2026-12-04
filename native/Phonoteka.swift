import AppKit
import SwiftUI

@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate {
  let library = Library()

  func applicationDidFinishLaunching(_ notification: Notification) { library.connect() }

  func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
    library.helper.shutdown { sender.reply(toApplicationShouldTerminate: true) }
      ? .terminateLater : .terminateNow
  }
}

extension Notification.Name {
  static let focusSearch = Notification.Name("FocusSearch")
}

private struct LibraryCommands: Commands {
  @Environment(\.openWindow) private var openWindow
  var body: some Commands {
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
    Window("Фонотека", id: "library") {
      SearchWindow(library: delegate.library)
    }
    .defaultSize(width: 940, height: 610)
    .commands { LibraryCommands() }
    Settings { SettingsWindow(library: delegate.library) }
  }
}
