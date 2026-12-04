import AppKit
import SwiftUI

@MainActor
final class Library: ObservableObject {
  @Published var query = ""
  @Published var search = SearchState()
  @Published var ready = false
  @Published var connectionError: String?
  @Published var saveStatus = ""
  @Published var saving: String?
  @Published var saved: URL?
  private var destination: URL?
  let helper = HelperClient()

  init() {
    helper.onEvent = { [weak self] in self?.receive($0) }
    helper.onDisconnect = { [weak self] in self?.disconnected() }
  }

  var selected: Recording? { search.rows.first { $0.id == search.selectedID } }

  func connect() {
    connectionError = nil
    do { try helper.start() } catch { disconnected() }
  }

  private func disconnected() {
    ready = false
    connectionError = "Связь с поиском потеряна."
    search = SearchState()
    if saving != nil { saveStatus = "Сохранение прервано. Проверьте выбранную папку." }
    saving = nil
    destination = nil
  }

  private func send(_ request: HelperRequest) {
    do { try helper.send(request) } catch {
      helper.disconnect()
      disconnected()
    }
  }

  func find() {
    let term = query.trimmingCharacters(in: .whitespacesAndNewlines)
    guard ready, !term.isEmpty else { return }
    guard term.unicodeScalars.count <= 256 else {
      search.status = "Сократите запрос до 256 символов."
      return
    }
    stopSearch()
    let id = UUID().uuidString
    search.begin(id: id)
    send(HelperRequest(id: id, op: "search", query: term))
  }

  func stopSearch() {
    guard let id = search.activeID else { return }
    search.stop()
    send(HelperRequest(id: id, op: "cancel"))
  }

  func chooseDestination(_ book: Recording) {
    guard let filename = book.filename, saving == nil else { return }
    let panel = NSSavePanel()
    panel.nameFieldStringValue = filename
    panel.canCreateDirectories = true
    guard panel.runModal() == .OK, let url = panel.url else { return }
    let id = UUID().uuidString
    saving = id
    destination = url
    saved = nil
    saveStatus = "Сохраняется \(url.lastPathComponent)…"
    send(HelperRequest(id: id, op: "save", item: book.id, path: url.path))
  }

  func stopSaving() {
    if let saving { send(HelperRequest(id: saving, op: "cancel")) }
  }

  private func receive(_ event: HelperEvent) {
    if event.type == "ready" {
      ready = true
      return
    }
    if let saving, event.id == saving {
      switch event.type {
      case "done":
        saved = destination
        saveStatus = "Файл сохранён"
      case "error":
        saveStatus = event.message ?? "Не удалось сохранить файл."
      default: return
      }
      self.saving = nil
      destination = nil
    } else {
      search.receive(event)
    }
  }
}

@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate {
  let library = Library()

  func applicationDidFinishLaunching(_ notification: Notification) {
    library.connect()
  }

  func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
    library.helper.shutdown { sender.reply(toApplicationShouldTerminate: true) }
      ? .terminateLater : .terminateNow
  }

  func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { true }
}

private struct BookRow: View {
  let book: Recording

  var body: some View {
    HStack(spacing: 10) {
      Text(String(book.title.prefix(1)))
        .font(.system(.title2, design: .serif))
        .foregroundStyle(.primary)
        .frame(width: 32, height: 42)
        .background(.secondary.opacity(0.12), in: RoundedRectangle(cornerRadius: 3))
        .overlay(alignment: .leading) { Rectangle().fill(.secondary.opacity(0.6)).frame(width: 3) }
        .accessibilityHidden(true)
      VStack(alignment: .leading, spacing: 3) {
        Text(book.title).font(.headline).lineLimit(2)
        Text(
          [book.readers?.joined(separator: ", "), book.duration, book.source]
            .compactMap { $0 }.filter { !$0.isEmpty }.joined(separator: " · ")
        )
        .font(.subheadline).foregroundStyle(.secondary)
      }
    }
    .padding(.vertical, 4)
  }
}

struct SearchWindow: View {
  @ObservedObject var library: Library
  @FocusState private var queryFocused: Bool

  var body: some View {
    VStack(spacing: 0) {
      HStack {
        TextField("Название или автор", text: $library.query)
          .focused($queryFocused)
          .onSubmit { library.find() }
          .accessibilityLabel("Название или автор")
        Button("Найти") { library.find() }
          .disabled(
            !library.ready || library.query.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
        if library.search.activeID != nil {
          Button("Остановить") { library.stopSearch() }
        }
      }.padding()
      Divider()
      if library.search.rows.isEmpty {
        ContentUnavailableView(
          "Поиск аудиокниг", systemImage: "books.vertical",
          description: Text("Введите название книги или имя автора для поиска в LibriVox.")
        )
        .frame(maxWidth: .infinity, maxHeight: .infinity)
      } else {
        HSplitView {
          List(library.search.rows, selection: $library.search.selectedID) { book in
            BookRow(book: book).tag(book.id)
          }.frame(minWidth: 240)
          ScrollView {
            if let book = library.selected {
              VStack(alignment: .leading, spacing: 12) {
                Text(book.source).font(.subheadline).foregroundStyle(.secondary)
                Text(book.title).font(.system(.title, design: .serif)).textSelection(.enabled)
                if let author = book.author, !author.isEmpty { Text(author) }
                if let readers = book.readers, !readers.isEmpty {
                  Text("Читают: " + readers.joined(separator: ", "))
                }
                if let duration = book.duration { Text("Длительность: " + duration) }
                Divider()
                if let filename = book.filename {
                  Button(
                    filename.hasSuffix(".torrent")
                      ? "Сохранить .torrent…" : "Сохранить аудиокнигу…",
                    systemImage: "arrow.down.to.line"
                  ) { library.chooseDestination(book) }
                  .disabled(library.saving != nil || !library.ready)
                } else {
                  Text("Прямое сохранение недоступно").foregroundStyle(.secondary)
                }
              }.frame(maxWidth: .infinity, alignment: .leading).padding(20)
            }
          }.frame(minWidth: 240)
        }
      }
      Divider()
      VStack(alignment: .leading, spacing: 6) {
        if let error = library.connectionError {
          HStack {
            Text(error)
            Button("Восстановить поиск") { library.connect() }
          }
        } else {
          Text(
            !library.ready
              ? "Открывается библиотека…"
              : (library.search.status.isEmpty ? "Источник: LibriVox" : library.search.status))
        }
        if !library.saveStatus.isEmpty {
          HStack {
            Text(library.saveStatus)
            if library.saving != nil {
              ProgressView().controlSize(.small)
              Button("Отменить сохранение") { library.stopSaving() }
            } else if let url = library.saved {
              Button("Показать в Finder") { NSWorkspace.shared.activateFileViewerSelecting([url]) }
            }
          }
        }
      }.font(.callout).frame(maxWidth: .infinity, alignment: .leading).padding(12)
    }
    .frame(minWidth: 600, minHeight: 360)
    .onAppear { queryFocused = true }
    .onReceive(NotificationCenter.default.publisher(for: .focusSearch)) { _ in queryFocused = true }
  }
}

extension Notification.Name {
  static let focusSearch = Notification.Name("FocusSearch")
}

@main
struct PhonotekaApp: App {
  @NSApplicationDelegateAdaptor(AppDelegate.self) private var delegate

  var body: some Scene {
    Window("Фонотека", id: "library") {
      SearchWindow(library: delegate.library)
    }
    .defaultSize(width: 860, height: 520)
    .commands {
      CommandGroup(after: .textEditing) {
        Button("Найти книгу") { NotificationCenter.default.post(name: .focusSearch, object: nil) }
          .keyboardShortcut("f", modifiers: .command)
      }
    }
  }
}
