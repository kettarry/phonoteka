import AppKit
import SwiftUI

struct SessionState {
  var saved: Bool?
  var action: String?
  var request: String?
  var message: String?
  var browserPage: URL?
}

@MainActor
final class Library: ObservableObject {
  @Published var draft = SearchDraft()
  @Published var inputError: SearchInputError?
  @Published var search = SearchState()
  @Published private(set) var ready = false
  @Published private(set) var connectionError: String?
  @Published private(set) var sources: [SourceOption] = []
  @Published private(set) var sessions: [String: SessionState] = [:]
  @Published private(set) var settingsRequest: String?
  @Published private(set) var settingsError: String?
  @Published private(set) var changedSources = false
  @Published private(set) var saving: String?
  @Published private(set) var saveStatus = ""
  @Published private(set) var bytes: Int64 = 0
  @Published private(set) var total: Int64?
  @Published private(set) var saved: URL?
  @Published private(set) var savedTorrent = false
  @Published private(set) var saveFailed = false
  @Published private var recovery: DownloadRecovery?
  @Published var showingShelf = false
  @Published private(set) var shelf: [ShelfEntry] = []
  @Published private(set) var shelfLoaded = false
  @Published private(set) var shelfError: String?
  @Published var shelfSelectedID: String?
  private enum ShelfOperation {
    case list
    case add(String)
    case remove(String)
  }
  @Published private var shelfRequest: String?
  private var shelfOperation: ShelfOperation = .list
  private var shelfBuffer: [ShelfEntry] = []
  var shelfBusy: Bool { shelfRequest != nil }
  var visibleSelection: Recording? {
    showingShelf ? shelf.first { $0.id == shelfSelectedID }?.book : search.selected
  }
  func onShelf(_ id: String) -> Bool { shelf.contains { $0.id == id } }

  func loadShelf() {
    guard ready, !shelfBusy else { return }
    shelfBuffer.removeAll()
    requestShelf(.list, op: "shelfList")
  }

  func toggleShelf(_ book: Recording) {
    guard ready, shelfLoaded, !shelfBusy else { return }
    if onShelf(book.id) {
      requestShelf(.remove(book.id), op: "shelfRemove", item: book.id)
    } else {
      requestShelf(.add(book.id), op: "shelfAdd", item: book.id)
    }
  }

  private func requestShelf(_ operation: ShelfOperation, op: String, item: String? = nil) {
    let id = UUID().uuidString
    shelfError = nil
    shelfOperation = operation
    shelfRequest = id
    send(HelperRequest(id: id, op: op, item: item))
  }

  private func receiveShelf(_ event: HelperEvent) {
    if event.type == "error" {
      shelfError = event.message ?? "Не удалось обновить избранное."
    } else {
      switch (shelfOperation, event.type) {
      case (.list, "shelfItems"):
        if let rows = event.items {
          let entries = rows.compactMap(ShelfEntry.init)
          if entries.count == rows.count {
            shelfBuffer.append(contentsOf: entries)
            return
          }
        }
        shelfError = "Не удалось прочитать запись в избранном."
      case (.list, "done"):
        shelf = shelfBuffer
        shelfLoaded = true
      case (.add(let expected), "done"):
        if let row = event.items?.first, let entry = ShelfEntry(row), entry.id == expected {
          shelf.removeAll { $0.id == expected }
          shelf.insert(entry, at: 0)
        } else {
          shelfError = "Не удалось подтвердить добавление в избранное."
        }
      case (.remove(let id), "done"):
        shelf.removeAll { $0.id == id }
      default: return
      }
    }
    if !shelf.contains(where: { $0.id == shelfSelectedID }) { shelfSelectedID = shelf.first?.id }
    shelfBuffer.removeAll()
    shelfRequest = nil
  }

  private func recording(_ id: String, fromShelf: Bool) -> Recording? {
    if fromShelf { return shelf.first { $0.id == id }?.book }
    return search.rows.first { $0.id == id }
  }
  var rejectedSaveID: String? { recovery?.needsLogin == true ? recovery?.item : nil }
  private var loginSave: (request: String, book: Recording, torrent: Bool)?
  private var lastSave: (id: String, torrent: Bool, fromShelf: Bool)?
  var canChooseAnotherFolder: Bool {
    guard ready, saveFailed, rejectedSaveID == nil, let lastSave else { return false }
    return recording(lastSave.id, fromShelf: lastSave.fromShelf) != nil
  }
  func chooseAnotherFolder() {
    guard canChooseAnotherFolder, let lastSave,
      let book = recording(lastSave.id, fromShelf: lastSave.fromShelf)
    else { return }
    save(book, torrent: lastSave.torrent)
  }
  private var destination: URL?
  private var savingTorrent = false
  private var restoreTerms: SearchTerms?
  private var repeatOnConnect = false
  let helper = HelperClient()
  lazy var coverRequests = CatalogCoverRequests { [weak self] in self?.send($0) }

  init() {
    helper.onEvent = { [weak self] in self?.receive($0) }
    helper.onDisconnect = { [weak self] in self?.disconnected($0) }
  }

  func sourceName(_ id: String) -> String { sources.first { $0.id == id }?.name ?? id }
  var enabledIDs: [String] { sources.filter(\.enabled).map(\.id) }

  func connect(recover: Bool = false) {
    repeatOnConnect = recover
    connectionError = nil
    do { try helper.start() } catch {
      disconnected(
        "Не удалось запустить поисковый процесс. Проверьте комплект приложения и путь профиля.")
    }
  }

  private func disconnected(_ reason: String?) {
    coverRequests.disconnect()
    ready = false
    connectionError = connectionError ?? reason ?? "Связь с поиском потеряна."
    restoreTerms = search.terms ?? restoreTerms
    search = SearchState()
    settingsRequest = nil
    shelfRequest = nil
    shelfBuffer.removeAll()
    shelfLoaded = false
    sessions.removeAll()
    loginSave = nil
    recovery = nil
    if saving != nil {
      saveStatus = "Сохранение прервано. Проверьте выбранную папку."
      saveFailed = true
    }
    saving = nil
    destination = nil
  }

  private func send(_ request: HelperRequest) {
    do { try helper.send(request) } catch {
      helper.disconnect()
      disconnected(nil)
    }
  }

  func addReader() {
    do {
      try draft.addReader()
      inputError = nil
    } catch let error as SearchInputError { inputError = error } catch {
      assertionFailure("Unexpected reader validation error")
    }
  }

  func find() {
    guard ready else { return }
    do {
      let terms = try draft.submitted()
      inputError = nil
      begin(terms)
    } catch let error as SearchInputError { inputError = error } catch {
      assertionFailure("Unexpected query validation error")
    }
  }

  private func begin(_ terms: SearchTerms) {
    stopSearch()
    guard ready else { return }
    changedSources = false
    loginSave = nil
    recovery = nil
    restoreTerms = terms
    search.begin(terms, sources: enabledIDs)
    for source in enabledIDs { searchSource(source, terms) }
  }

  func repeatSearch() {
    guard let terms = search.terms ?? restoreTerms else { return }
    begin(terms)
  }

  func retry(source: String) {
    guard let terms = search.terms, enabledIDs.contains(source) else { return }
    if let current = search.responses[source]?.request {
      send(HelperRequest(id: current, op: "cancel"))
    }
    searchSource(source, terms)
  }

  private func searchSource(_ source: String, _ terms: SearchTerms) {
    guard ready else { return }
    let id = UUID().uuidString
    search.start(source: source, id: id)
    send(
      HelperRequest(
        id: id, op: "search", query: terms.query, readers: terms.readers, mode: terms.mode,
        source: source))
  }

  func stopSearch() {
    let ids = search.activeIDs
    search.stop()
    for id in ids { send(HelperRequest(id: id, op: "cancel")) }
  }

  func loadSettings() {
    guard settingsRequest == nil else { return }
    let id = UUID().uuidString
    settingsRequest = id
    settingsError = nil
    send(HelperRequest(id: id, op: "settings"))
  }

  func toggleSource(_ source: String, enabled: Bool) {
    guard ready, settingsRequest == nil else { return }
    let switches = sources.map {
      SourceSwitch(id: $0.id, name: $0.name, enabled: $0.id == source ? enabled : $0.enabled)
    }
    let id = UUID().uuidString
    settingsRequest = id
    settingsError = nil
    send(HelperRequest(id: id, op: "setSources", sources: switches))
  }

  func inspectSessions() {
    guard ready else { return }
    for source in sources where source.account && sessions[source.id]?.request == nil {
      session(source.id, "status")
    }
  }

  var changingAccount: Bool {
    sessions.values.contains { $0.action == "login" || $0.action == "logout" }
  }

  @discardableResult
  func session(_ source: String, _ action: String) -> String? {
    guard ready, sessions[source]?.request == nil, action == "status" || !changingAccount else {
      return nil
    }
    let id = UUID().uuidString
    sessions[source] = SessionState(
      saved: sessions[source]?.saved, action: action, request: id, message: nil)
    send(HelperRequest(id: id, op: "session", source: source, action: action))
    return ready ? id : nil
  }

  func cancelLogin(_ source: String) {
    if let state = sessions[source], state.action == "login", let id = state.request {
      send(HelperRequest(id: id, op: "cancel"))
    }
  }

  func loginAndSave(_ book: Recording) {
    guard book.candidate != true, book.filename != nil, saving == nil,
      let id = session(book.source, "login")
    else { return }
    sessions[book.source]?.browserPage = book.browserPage
    loginSave = (id, book, recovery?.item == book.id && recovery?.torrent == true)
  }

  func save(_ book: Recording, torrent: Bool = false) {
    guard ready, saving == nil,
      let filename = torrent ? book.torrentFilename ?? book.filename : book.filename
    else { return }
    let prior = recovery?.previousPath(item: book.id, torrent: torrent)
    let panel = NSSavePanel()
    panel.nameFieldStringValue = prior?.lastPathComponent ?? filename
    if let prior { panel.directoryURL = prior.deletingLastPathComponent() }
    panel.canCreateDirectories = true
    guard panel.runModal() == .OK, let url = panel.url, saving == nil, ready else { return }
    let id = UUID().uuidString
    saving = id
    recovery = nil
    lastSave = (book.id, torrent, book.addedAt != nil)
    destination = url
    savingTorrent = torrent || filename.lowercased().hasSuffix(".torrent")
    bytes = 0
    total = nil
    saved = nil
    saveFailed = false
    saveStatus = "Сохраняется \(url.lastPathComponent)…"
    send(
      HelperRequest(
        id: id, op: "save", item: book.id, path: url.path,
        action: book.addedAt == nil ? nil : "shelf", kind: savingTorrent ? "torrent" : "audio"
      ))
  }

  func cancelSave() {
    if let saving { send(HelperRequest(id: saving, op: "cancel")) }
  }

  func openSavedTorrent() {
    guard let saved, savedTorrent else { return }
    guard
      let client = NSWorkspace.shared.urlForApplication(
        toOpen: URL(fileURLWithPath: "example.torrent"))
    else {
      saveStatus = "Установите торрент-клиент, чтобы открыть файл."
      return
    }
    NSWorkspace.shared.open(
      [saved], withApplicationAt: client, configuration: NSWorkspace.OpenConfiguration()
    ) { _, error in
      if error != nil {
        DispatchQueue.main.async { self.saveStatus = "Не удалось открыть файл в торрент-клиенте." }
      }
    }
  }

  private func receive(_ event: HelperEvent) {
    if coverRequests.receive(event) { return }
    if event.type == "ready" {
      loadSettings()
      return
    }
    guard let id = event.id else {
      if event.type == "error" { connectionError = event.message ?? "Не удалось открыть профиль." }
      return
    }
    if id == shelfRequest {
      receiveShelf(event)
      return
    }
    if id == settingsRequest {
      settingsRequest = nil
      if let updated = event.sources, event.type == "done" {
        if ready && updated != sources && search.terms != nil { changedSources = true }
        let firstConnection = !ready
        sources = updated
        ready = true
        if firstConnection { loadShelf() }
        if repeatOnConnect, let terms = restoreTerms {
          repeatOnConnect = false
          begin(terms)
        }
      } else {
        settingsError = event.message ?? "Не удалось получить настройки."
        if !ready {
          connectionError = settingsError
          helper.disconnect()
        }
      }
      return
    }
    if let source = sessions.first(where: { $0.value.request == id })?.key {
      let previous = sessions[source]
      guard event.type == "done" || event.type == "error" else { return }
      let continuation = loginSave?.request == id ? loginSave : nil
      if continuation != nil { loginSave = nil }
      if event.external == true {
        let target = previous?.browserPage ?? BrowserTracker(rawValue: source)?.searchPage
        let opened = target.map { NSWorkspace.shared.open($0) } ?? false
        sessions[source] = SessionState(
          saved: previous?.saved,
          message: opened
            ? "Продолжите в браузере. Вход останется в браузере."
            : "Не удалось открыть браузер по умолчанию.")
      } else if event.type == "done" {
        sessions[source] = SessionState(saved: event.saved)
        if previous?.action == "login", event.saved == true, recovery?.source == source {
          recovery?.confirmLogin(source: source)
          saveFailed = false
          saveStatus = ""
        }
        if let continuation, event.saved == true,
          let book = visibleSelection, book.id == continuation.book.id, book.source == source
        {
          save(book, torrent: continuation.torrent)
        }
      } else if event.type == "error" {
        sessions[source] = SessionState(
          saved: previous?.action == "status" ? nil : previous?.saved,
          message: event.message ?? "Не удалось обновить вход.")
      }
      return
    }
    if id == saving {
      switch event.type {
      case "progress":
        bytes = event.bytes ?? bytes
        total = event.total
        return
      case "done":
        saved = destination
        savedTorrent = savingTorrent
        saveStatus = "Файл сохранён"
      case "error":
        if event.code == "login_required", let source = event.source, let lastSave, let destination,
          recording(lastSave.id, fromShelf: lastSave.fromShelf)?.source == source
        {
          recovery = DownloadRecovery(
            source: source, item: lastSave.id, torrent: lastSave.torrent, destination: destination)
          sessions[source, default: SessionState()].saved = false
        }
        saveStatus = event.message ?? "Не удалось сохранить файл."
        saveFailed = true
      default: return
      }
      saving = nil
      destination = nil
      return
    }
    search.receive(event)
  }
}
