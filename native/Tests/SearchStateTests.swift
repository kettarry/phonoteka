import Foundation

@main
struct SearchStateTests {
  static func main() throws {
    let decoder = JSONDecoder()
    func event(_ json: String) throws -> HelperEvent {
      try decoder.decode(HelperEvent.self, from: Data(json.utf8))
    }
    try checkFavorites()
    let destination = URL(fileURLWithPath: "/tmp/Книга.torrent")
    var recovery = DownloadRecovery(
      source: "rutracker", item: "book", torrent: true, destination: destination)
    recovery.confirmLogin(source: "nnmclub")
    precondition(recovery.needsLogin)
    recovery.confirmLogin(source: "rutracker")
    precondition(!recovery.needsLogin)
    precondition(recovery.previousPath(item: "book", torrent: true) == destination)
    precondition(recovery.previousPath(item: "other", torrent: true) == nil)
    precondition(recovery.previousPath(item: "book", torrent: false) == nil)
    for (tracker, page, valid) in [
      ("rutracker", "https://rutracker.org/forum/viewtopic.php?t=17", true),
      ("nnmclub", "https://nnmclub.to/forum/viewtopic.php?t=6427", true),
      ("kinozal", "https://kinozal.me/details.php?id=23", true),
      ("rutracker", "https://nnmclub.to/forum/viewtopic.php?t=17", false),
      ("rutracker", "https://rutracker.org/forum/viewtopic.php?t=17&redirect=other", false),
      ("rutracker", "https://rutracker.org/forum/login.php?t=17", false),
    ] {
      let response = try event(
        """
        {"v":1,"id":"s","type":"results","source":"\(tracker)","items":[{"id":"book","title":"Книга","page":"\(page)","requiresLogin":true}]}
        """)
      var book = response.items![0]
      book.source = tracker
      precondition((book.browserPage != nil) == valid && book.requiresLogin == true)
    }
    var draft = SearchDraft()
    draft.pendingReader = "  Анна Белова  "
    let firstQuery = try draft.submitted()
    precondition(firstQuery.query.isEmpty && firstQuery.readers == ["Анна Белова"])
    draft.pendingReader = "анна белова"
    try draft.addReader()
    precondition(draft.readers.count == 1 && draft.pendingReader.isEmpty)
    draft.readers = (1...12).map { "Чтец " + String($0) }
    draft.pendingReader = "Тринадцатый"
    do {
      _ = try draft.submitted()
      preconditionFailure("Допущен 13-й чтец")
    } catch let error as SearchInputError { precondition(error.field == .reader) }
    precondition(draft.pendingReader == "Тринадцатый")
    draft.pendingReader = ""
    draft.query = String(repeating: "я", count: 257)
    do {
      _ = try draft.submitted()
      preconditionFailure("Слишком длинный запрос")
    } catch let error as SearchInputError { precondition(error.field == .query) }

    var state = SearchState()
    let sources = ["librivox", "rutor"]
    state.begin(firstQuery, sources: sources)
    state.start(source: "librivox", id: "old")
    state.begin(firstQuery, sources: sources)
    state.start(source: "librivox", id: "a")
    state.start(source: "rutor", id: "b")
    state.receive(
      try event(
        #"{"v":1,"id":"old","type":"results","source":"librivox","items":[{"id":"old","title":"Старая"}]}"#
      ))
    precondition(state.rows.isEmpty)
    state.receive(
      try event(
        #"{"v":1,"id":"a","type":"results","source":"librivox","items":[{"id":"first","title":"Запись"}]}"#
      ))
    precondition(state.selectedID == "first" && state.isRunning)
    state.receive(try event(#"{"v":1,"id":"a","type":"done"}"#))
    state.receive(try event(#"{"v":1,"id":"b","type":"error","message":"Источник недоступен"}"#))
    precondition(!state.isRunning && state.failedCount == 1 && state.answeredCount == 2)
    state.start(source: "rutor", id: "retry")
    state.receive(
      try event(
        #"{"v":1,"id":"b","type":"results","source":"rutor","items":[{"id":"late","title":"Поздняя"}]}"#
      ))
    state.receive(
      try event(
        #"{"v":1,"id":"retry","type":"results","source":"rutor","items":[{"id":"second","title":"Запись"}]}"#
      ))
    precondition(state.rows.map(\.id) == ["first", "second"] && state.selectedID == "first")
    state.stop()
    state.receive(try event(#"{"v":1,"id":"retry","type":"error","message":"Отменено"}"#))
    precondition(state.rows.count == 2 && state.failedCount == 0 && !state.isRunning)
    state.begin(firstQuery, sources: ["rutracker"])
    state.start(source: "rutracker", id: "guest")
    state.receive(
      try event(
        #"{"v":1,"id":"guest","type":"results","source":"rutracker","items":[{"id":"maybe","title":"Гость","candidate":true,"origin":"catalog","seeds":0,"observed":100}],"failed":true,"notes":["Каталог"]}"#
      ))
    precondition(state.confirmed.isEmpty && state.showCandidates && state.selectedID == "maybe")
    let candidate = state.candidates[0]
    precondition(candidate.provenance == "Из каталога")
    precondition(candidate.seedSummary(at: Date(timeIntervalSince1970: 1899)) == "0 · 29 мин назад")
    precondition(
      candidate.seedSummary(at: Date(timeIntervalSince1970: 1900)) == "0 · 30 мин назад · устарело")
    state.receive(try event(#"{"v":1,"id":"guest","type":"done"}"#))
    precondition(state.failedCount == 1 && state.responses["rutracker"]?.notes == ["Каталог"])
    state.start(source: "rutracker", id: "retry-guest")
    state.receive(
      try event(
        #"{"v":1,"id":"retry-guest","type":"results","source":"rutracker","items":[{"id":"new","title":"Другая"},{"id":"maybe","title":"Гость","origin":"site"}]}"#
      ))
    precondition(
      state.confirmed.count == 2 && state.selectedID == "maybe" && state.candidates.isEmpty)
    precondition(state.confirmed[0].seedSummary(at: Date()) == "Нет данных")
    draft = SearchDraft(query: "  роман  ", readers: ["Анна", "Иван"], mode: "any")
    let any = try draft.submitted()
    precondition(any.mode == "any" && any.query == "роман")
    draft.readers.removeLast()
    let single = try draft.submitted()
    precondition(single.mode == "all")
    try checkProtocol()
    print("Проверены частичная выдача, выбор, отмена, запоздалый ответ и ошибка.")
  }

  private static func checkFavorites() throws {
    let json = """
      [
        {"id":"a","source":"rutor","title":"Запись","readers":["Анна","АННА","Иван"],"author":"Бунин, Толстой","authors":["Бунин","Толстой"," ТОЛСТОЙ "],"addedAt":86400},
        {"id":"b","source":"nnmclub","title":"Запись","readers":["Иван"],"author":"толстой","addedAt":86399},
        {"id":"c","source":"rutracker","title":"Без сведений","readers":[" "],"addedAt":7200}
      ]
      """
    let rows = try JSONDecoder().decode([Recording].self, from: Data(json.utf8))
    let entries = rows.compactMap(ShelfEntry.init)
    precondition(entries.count == 3 && entries[0].book.source == "rutor")
    precondition(
      ShelfGrouping.reader.groups(entries).map { $0.entries.map(\.id) } == [
        ["a"], ["a", "b"], ["c"],
      ])
    precondition(
      ShelfGrouping.author.groups(entries).map(\.title) == ["Бунин", "Толстой", "Автор не указан"])
    precondition(
      ShelfGrouping.author.groups(entries).map { $0.entries.map(\.id) } == [
        ["a"], ["a", "b"], ["c"],
      ])
    var utc = Calendar(identifier: .gregorian)
    utc.timeZone = TimeZone(secondsFromGMT: 0)!
    precondition(
      ShelfGrouping.date.groups(entries, calendar: utc).map { $0.entries.map(\.id) } == [
        ["a"], ["b", "c"],
      ])
    utc.timeZone = TimeZone(secondsFromGMT: 3600)!
    precondition(
      ShelfGrouping.date.groups(entries, calendar: utc).map { $0.entries.map(\.id) } == [
        ["a", "b"], ["c"],
      ])
  }

  private static func checkProtocol() throws {
    let livePipe = Pipe()
    let ready = DispatchSemaphore(value: 0)
    DispatchQueue.global().async {
      try? HelperClient.readEvents(from: livePipe.fileHandleForReading) { event in
        if event.type == "ready" { ready.signal() }
      }
    }
    try livePipe.fileHandleForWriting.write(
      contentsOf: Data((#"{"v":1,"type":"ready"}"# + "\n").utf8))
    let deliveredWhileOpen = ready.wait(timeout: .now() + 2)
    try livePipe.fileHandleForWriting.close()
    precondition(
      deliveredWhileOpen == .success, "Сигнал готовности должен приходить при открытом канале")

    func decodeLines(_ lines: String) throws -> [HelperEvent] {
      let pipe = Pipe()
      try pipe.fileHandleForWriting.write(contentsOf: Data(lines.utf8))
      try pipe.fileHandleForWriting.close()
      var events: [HelperEvent] = []
      try HelperClient.readEvents(from: pipe.fileHandleForReading) { events.append($0) }
      return events
    }
    let frames = try decodeLines(
      """
      {"v":1,"type":"ready"}
      {"v":1,"id":"s","type":"done"}

      """)
    precondition(frames.map(\.type) == ["ready", "done"])
    for invalid in [#"{"v":2,"type":"ready"}"# + "\n", #"{"v":1,"type":"rea"#] {
      do {
        _ = try decodeLines(invalid)
        preconditionFailure("Повреждённое сообщение должно прервать соединение")
      } catch {}
    }
  }
}
