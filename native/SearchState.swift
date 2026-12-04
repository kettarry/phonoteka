import Foundation

struct Recording: Decodable, Identifiable {
  let id: String
  let title: String
  let author: String?
  let readers: [String]?
  let duration: String?
  let filename: String?
  var source = ""

  enum CodingKeys: String, CodingKey { case id, title, author, readers, duration, filename }
}

struct HelperEvent: Decodable {
  let v: Int
  let id: String?
  let type: String
  let source: String?
  let items: [Recording]?
  let message: String?
}

struct HelperRequest: Encodable {
  let v = 1
  let id: String
  let op: String
  var query: String?
  var item: String?
  var path: String?
}

struct SearchState {
  var activeID: String?
  var rows: [Recording] = []
  var selectedID: String?
  var status = ""

  mutating func begin(id: String) {
    self = SearchState(activeID: id, status: "Идёт поиск…")
  }

  mutating func stop() {
    activeID = nil
    status = "Поиск остановлен"
  }

  mutating func receive(_ event: HelperEvent) {
    guard let activeID, event.id == activeID else { return }
    switch event.type {
    case "results":
      for var recording in event.items ?? [] {
        recording.source = event.source ?? ""
        rows.append(recording)
      }
      if selectedID == nil { selectedID = rows.first?.id }
      status = "Ответил источник «" + (event.source ?? "") + "». Поиск продолжается…"
    case "done":
      self.activeID = nil
      status =
        rows.isEmpty
        ? "Совпадений нет. Попробуйте другое название или автора."
        : "Найдено записей: \(rows.count)"
    case "error":
      self.activeID = nil
      status = event.message ?? "Не удалось выполнить поиск."
    default: break
    }
  }
}
