import Foundation

struct Recording: Decodable, Identifiable {
  let id: String
  let title: String
  let author: String?
  let authors: [String]?
  let readers: [String]?
  let matched: [String]?
  let duration: String?
  let size: Int64?
  let seeds: Int64?
  let observed: Double?
  let origin: String?
  let candidate: Bool?
  let requiresLogin: Bool?
  let coverURL: String?
  let page: String?
  let filename: String?
  let torrentFilename: String?
  var addedAt: Double?
  private var sourceID: String?
  var source: String {
    get { sourceID ?? "" }
    set { sourceID = newValue }
  }
  enum CodingKeys: String, CodingKey {
    case id, title, author, authors, readers, matched, duration, size, seeds, observed, origin,
      candidate,
      page, filename, torrentFilename, requiresLogin, addedAt, coverURL
    case sourceID = "source"
  }

  var browserPage: URL? {
    guard let page, let parts = URLComponents(string: page), parts.scheme == "https",
      parts.user == nil, parts.password == nil, parts.port == nil || parts.port == 443
    else { return nil }
    guard let tracker = BrowserTracker(rawValue: source) else { return parts.url }
    let field = tracker == .kinozal ? "id" : "t"
    guard parts.host == tracker.searchPage.host,
      parts.path == (tracker == .kinozal ? "/details.php" : "/forum/viewtopic.php"),
      let query = parts.queryItems, query.count == 1, query[0].name == field,
      let number = query[0].value, !number.isEmpty,
      number.utf8.allSatisfy({ (48...57).contains($0) })
    else { return nil }
    return parts.url
  }

  var coverTopic: CoverTopic? {
    guard source == "rutracker" || coverURL?.isEmpty != false else { return nil }
    switch source {
    case "rutracker":
      break
    case "kinozal":
      guard origin == "catalog" || origin == "index" || addedAt != nil else { return nil }
    case "librivox":
      let prefix = "https://librivox.org/"
      guard addedAt != nil, let page, page.hasPrefix(prefix), page.hasSuffix("/") else { return nil }
      let slug = String(page.dropFirst(prefix.count).dropLast())
      guard slug.range(of: #"\A[A-Za-z0-9][A-Za-z0-9_-]{0,255}\z"#, options: .regularExpression) != nil
      else { return nil }
      return CoverTopic(source: source, id: slug)
    case "rutor":
      guard addedAt != nil, let page, let id = Self.ruTorTopicID(page) else { return nil }
      return CoverTopic(source: source, id: id)
    case "nnmclub":
      // Earlier versions saved some favourites without the poster from the topic page.
      guard addedAt != nil else { return nil }
    default:
      return nil
    }
    guard let page = browserPage,
      let id = URLComponents(url: page, resolvingAgainstBaseURL: false)?.queryItems?.first?.value,
      id.utf8.count <= 16
    else { return nil }
    return CoverTopic(source: source, id: id)
  }

  private static func ruTorTopicID(_ page: String) -> String? {
    guard let parts = URLComponents(string: page), parts.scheme == "https",
      parts.host == "rutor.is" || parts.host == "rutor.info", parts.user == nil,
      parts.password == nil, parts.port == nil, parts.query == nil, parts.fragment == nil
    else { return nil }
    var path = parts.percentEncodedPath.components(separatedBy: "/")
    if path.last == "" { path.removeLast() }
    guard (3...4).contains(path.count), path[0].isEmpty, path[1] == "torrent",
      (1...16).contains(path[2].utf8.count), path[2].utf8.allSatisfy({ (48...57).contains($0) })
    else { return nil }
    if path.count == 4 {
      guard let slug = path[3].removingPercentEncoding, !slug.isEmpty, slug != ".", slug != "..",
        !slug.contains("/"), !slug.contains("\\"), slug.rangeOfCharacter(from: .controlCharacters) == nil
      else { return nil }
    }
    return path[2]
  }

  var provenance: String {
    switch origin {
    case "catalog": "Из каталога"
    case "index": "Из локального индекса"
    default: "С сайта"
    }
  }

  func seedSummary(at now: Date) -> String {
    guard let seeds else { return "Нет данных" }
    guard let observed, observed.isFinite, observed >= 0, observed <= now.timeIntervalSince1970
    else {
      return "\(seeds) · давность неизвестна"
    }
    let minutes = Int((now.timeIntervalSince1970 - observed) / 60)
    let age =
      minutes < 1
      ? "только что"
      : minutes < 60
        ? "\(minutes) мин назад"
        : minutes < 1440 ? "\(minutes / 60) ч назад" : "\(minutes / 1440) дн. назад"
    return "\(seeds) · \(age)" + (minutes >= 30 ? " · устарело" : "")
  }
}

struct DownloadRecovery {
  let source: String
  let item: String
  let torrent: Bool
  let destination: URL
  private(set) var needsLogin = true

  mutating func confirmLogin(source: String) {
    if source == self.source { needsLogin = false }
  }

  func previousPath(item: String, torrent: Bool) -> URL? {
    self.item == item && self.torrent == torrent ? destination : nil
  }
}

enum BrowserTracker: String {
  case rutracker, kinozal, nnmclub

  var searchPage: URL {
    switch self {
    case .rutracker: URL(string: "https://rutracker.org/forum/tracker.php")!
    case .kinozal: URL(string: "https://kinozal.me/browse.php")!
    case .nnmclub: URL(string: "https://nnmclub.to/forum/tracker.php")!
    }
  }
}

struct SourceOption: Decodable, Identifiable, Equatable {
  let id: String
  let name: String
  var enabled: Bool
  let account: Bool
  let loginPage: String?
}

struct SourceSwitch: Encodable {
  let id: String
  let name: String
  let enabled: Bool
}

struct HelperEvent: Decodable {
  let v: Int
  let id: String?
  let type: String
  var coverURL: String?
  let source: String?
  let items: [Recording]?
  let code: String?
  let external: Bool?
  let message: String?
  let notes: [String]?
  let failed: Bool?
  let sources: [SourceOption]?
  let saved: Bool?
  let bytes: Int64?
  let total: Int64?
}

struct HelperRequest: Encodable {
  let v = 1
  let id: String
  let op: String
  var query: String?
  var readers: [String]?
  var mode: String?
  var source: String?
  var item: String?
  var path: String?
  var action: String?
  var kind: String?
  var sources: [SourceSwitch]?
}

enum SearchField { case query, reader }
struct SearchInputError: Error {
  let field: SearchField
  let message: String
}
struct SearchTerms: Equatable {
  let query: String
  let readers: [String]
  let mode: String
}
struct SearchDraft {
  var query = ""
  var pendingReader = ""
  var readers: [String] = []
  var mode = "all"

  mutating func addReader() throws {
    let reader = pendingReader.trimmingCharacters(in: .whitespacesAndNewlines)
    guard !reader.isEmpty else { return }
    guard reader.unicodeScalars.count <= 96 else {
      throw SearchInputError(field: .reader, message: "Сократите имя чтеца до 96 символов.")
    }
    if !readers.contains(where: { $0.caseInsensitiveCompare(reader) == .orderedSame }) {
      guard readers.count < 12 else {
        throw SearchInputError(
          field: .reader, message: "Можно добавить до 12 чтецов. Удалите одно имя.")
      }
      readers.append(reader)
    }
    pendingReader = ""
  }

  mutating func submitted() throws -> SearchTerms {
    let text = query.trimmingCharacters(in: .whitespacesAndNewlines)
    guard text.unicodeScalars.count <= 256 else {
      throw SearchInputError(field: .query, message: "Сократите запрос до 256 символов.")
    }
    try addReader()
    guard !text.isEmpty || !readers.isEmpty else {
      throw SearchInputError(field: .query, message: "Введите название, автора или имя чтеца.")
    }
    return SearchTerms(query: text, readers: readers, mode: readers.count > 1 ? mode : "all")
  }
}

struct SourceResponse {
  enum Phase { case waiting, running, complete, failed, stopped }
  var phase: Phase = .waiting
  var request: String?
  var notes: [String] = []
  var failed = false
}

struct SearchState {
  var terms: SearchTerms?
  private(set) var order: [String] = []
  private(set) var responses: [String: SourceResponse] = [:]
  private(set) var rows: [Recording] = []
  var selectedID: String?
  var showCandidates = false

  var selected: Recording? { rows.first { $0.id == selectedID } }
  var confirmed: [Recording] { rows.filter { $0.candidate != true } }
  var candidates: [Recording] { rows.filter { $0.candidate == true } }
  var activeIDs: [String] { responses.values.compactMap(\.request) }
  var isRunning: Bool { !activeIDs.isEmpty }
  var failedCount: Int { responses.values.filter { $0.phase == .failed }.count }
  var answeredCount: Int {
    responses.values.filter { $0.phase == .complete || $0.phase == .failed }.count
  }
  var stopped: Bool { responses.values.contains { $0.phase == .stopped } }

  mutating func begin(_ terms: SearchTerms, sources: [String]) {
    self = SearchState(
      terms: terms, order: sources,
      responses: Dictionary(uniqueKeysWithValues: sources.map { ($0, SourceResponse()) }))
  }

  mutating func start(source: String, id: String) {
    responses[source] = SourceResponse(phase: .running, request: id)
  }

  mutating func stop() {
    for source in order where responses[source]?.request != nil {
      responses[source]?.request = nil
      responses[source]?.phase = .stopped
    }
  }

  mutating func receive(_ event: HelperEvent) {
    guard let id = event.id, let source = order.first(where: { responses[$0]?.request == id })
    else { return }
    switch event.type {
    case "results":
      guard event.source == source else { return }
      let offset = rows.firstIndex { $0.source == source } ?? rows.endIndex
      rows.removeAll { $0.source == source }
      let received = (event.items ?? []).map { item in
        var item = item
        item.source = source
        return item
      }
      rows.insert(contentsOf: received, at: min(offset, rows.count))
      if !rows.contains(where: { $0.id == selectedID }) {
        selectedID = confirmed.first?.id ?? candidates.first?.id
      }
      if confirmed.isEmpty && !candidates.isEmpty { showCandidates = true }
      responses[source]?.notes = event.notes ?? []
      responses[source]?.failed = event.failed == true
    case "done", "error":
      guard var response = responses[source] else { return }
      if event.type == "error" {
        response.failed = true
        response.notes = [event.message ?? "Не удалось выполнить поиск."]
      }
      response.phase = response.failed ? .failed : .complete
      response.request = nil
      responses[source] = response
    default: break
    }
  }
}
