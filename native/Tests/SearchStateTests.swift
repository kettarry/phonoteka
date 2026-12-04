import Foundation

@main
struct SearchStateTests {
  static func main() async throws {
    try await checkCatalogCovers()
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

  @MainActor private static func checkCatalogCovers() async throws {
    let json =
      #"{"id":"book","source":"rutracker","title":"Трилогия","candidate":true,"origin":"catalog","page":"https://rutracker.org/forum/viewtopic.php?t=6653335"}"#
    let row = try JSONDecoder().decode(Recording.self, from: Data(json.utf8))
    let topic = CoverTopic(source: "rutracker", id: "6653335")
    precondition(row.coverTopic == topic)
    let siteJSON = json.replacingOccurrences(of: "catalog", with: "site")
    var oldSite = try JSONDecoder().decode(Recording.self, from: Data(siteJSON.utf8))
    precondition(oldSite.coverTopic == topic)
    oldSite.addedAt = 123
    precondition(oldSite.coverTopic == topic)
    let savedLibriVox = #"{"id":"shelf","source":"librivox","title":"Дубровский","page":"https://librivox.org/dubrovsky-by-alexander-pushkin/","addedAt":123}"#
    let savedBook = try JSONDecoder().decode(Recording.self, from: Data(savedLibriVox.utf8))
    precondition(savedBook.coverTopic == CoverTopic(source: "librivox", id: "dubrovsky-by-alexander-pushkin"))
    for bad in ["../other", "x/y", "x?secret", "%2Fx"] {
      let invalid = savedLibriVox.replacingOccurrences(of: "dubrovsky-by-alexander-pushkin", with: bad)
      let book = try JSONDecoder().decode(Recording.self, from: Data(invalid.utf8))
      precondition(book.coverTopic == nil)
    }
    let indexedJSON = String(json.dropLast()) + #","coverURL":"https://i129.fastpic.org/big/old.jpg"}"#
    let indexed = try JSONDecoder().decode(Recording.self, from: Data(indexedJSON.utf8))
    precondition(indexed.coverTopic == topic) // A stale archive URL can be refreshed from the live post.
    let savedNNM = #"{"id":"shelf","source":"nnmclub","title":"Гарри Поттер 1–7","page":"https://nnmclub.to/forum/viewtopic.php?t=273014","addedAt":123}"#
    var oldFavorite = try JSONDecoder().decode(Recording.self, from: Data(savedNNM.utf8))
    precondition(oldFavorite.coverTopic == CoverTopic(source: "nnmclub", id: "273014"))
    oldFavorite.addedAt = nil
    precondition(oldFavorite.coverTopic == nil)
    func ruTorRecording(_ page: String) throws -> Recording {
      try JSONDecoder().decode(Recording.self, from: JSONSerialization.data(withJSONObject: [
        "id": "shelf", "source": "rutor", "title": "Мастер и Маргарита", "addedAt": 123,
        "page": page,
      ]))
    }
    let ruTor = CoverTopic(source: "rutor", id: "885102")
    for path in ["https://rutor.is/torrent/885102", "https://rutor.info/torrent/885102/",
      "https://rutor.is/torrent/885102/master-i-margarita",
      "https://rutor.info/torrent/885102/Мастер/"] {
      var saved = try ruTorRecording(path)
      precondition(saved.coverTopic == ruTor)
      saved.addedAt = nil
      precondition(saved.coverTopic == nil)
    }
    for bad in ["http://rutor.is/torrent/885102", "https://rutor.is.evil/torrent/885102",
      "https://user@rutor.is/torrent/885102", "https://rutor.is:444/torrent/885102",
      "https://rutor.is/torrent/885102?x", "https://rutor.is/torrent/885102#x",
      "https://rutor.is/torrent/885102/x/y", "https://rutor.is/torrent/885102//",
      "https://rutor.is/torrent/885102/%2e%2e", "https://rutor.is/torrent/885102/x%2Fy",
      "https://rutor.is/torrent/885102%2Fx", "https://rutor.is/torrent/12345678901234567",
    ] {
      let saved = try ruTorRecording(bad)
      precondition(saved.coverTopic == nil, bad)
    }
    var requests: [HelperRequest] = []
    let covers = CatalogCoverRequests { requests.append($0) }
    let first = Task { await covers.resolve(topic) }
    let detail = Task { await covers.resolve(topic) }
    let deadline = ContinuousClock.now + .seconds(2)
    while requests.isEmpty {
      precondition(ContinuousClock.now < deadline)
      await Task.yield()
    }
    let lookup = requests[0]
    precondition(lookup.op == "cover" && lookup.item == topic.id && lookup.source == topic.source)
    let url = "https://i123.fastpic.org/big/cover.jpg"
    let reply = #"{"v":1,"id":"\#(lookup.id)","type":"done","coverURL":"\#(url)"}"#
    let event = try JSONDecoder().decode(HelperEvent.self, from: Data(reply.utf8))
    precondition(covers.receive(event))
    let images = await [first.value, detail.value, covers.resolve(topic)]
    precondition(images.allSatisfy { $0?.absoluteString == url } && requests.count == 1)

    var entered: [String] = []
    func start(_ id: String) async -> Task<URL?, Never> {
      let previous = entered.count
      let task = Task { @MainActor in
        entered.append(id)
        return await covers.resolve(CoverTopic(source: "rutracker", id: id))
      }
      while entered.count == previous {
        precondition(ContinuousClock.now < deadline)
        await Task.yield()
      }
      return task
    }

    let abandoned = await start("2")
    let third = await start("3")
    let fourth = await start("4")
    while requests.count < 4 {
      precondition(ContinuousClock.now < deadline)
      await Task.yield()
    }
    let old = requests.first { $0.item == "2" }!
    let queued = await start("5")
    abandoned.cancel()
    let cancelled = await abandoned.value
    precondition(cancelled == nil && requests.count == 5 && requests.last?.op == "cancel")
    let reopened = await start("2")

    func finish(_ request: HelperRequest, with value: String) throws {
      let reply = #"{"v":1,"id":"\#(request.id)","type":"done","coverURL":"\#(value)"}"#
      let event = try JSONDecoder().decode(HelperEvent.self, from: Data(reply.utf8))
      precondition(covers.receive(event))
    }
    try finish(old, with: "https://i123.fastpic.org/big/stale.jpg")
    while requests.count < 6 {
      precondition(ContinuousClock.now < deadline)
      await Task.yield()
    }
    precondition(requests[5].item == "5")
    try finish(requests[5], with: url)
    let queuedURL = await queued.value
    precondition(queuedURL?.absoluteString == url)
    while requests.count < 7 {
      precondition(ContinuousClock.now < deadline)
      await Task.yield()
    }
    let retry = requests[6]
    precondition(retry.item == "2" && retry.id != old.id)
    try finish(retry, with: url)
    let reopenedURL = await reopened.value
    precondition(reopenedURL?.absoluteString == url)
    covers.disconnect()
    let interrupted = await [third.value, fourth.value]
    precondition(interrupted.allSatisfy { $0 == nil })
    let beforeRetry = requests.count
    covers.discard(URL(string: url)!, for: topic)
    let refreshed = Task { await covers.resolve(topic) }
    while requests.count == beforeRetry {
      precondition(ContinuousClock.now < deadline)
      await Task.yield()
    }
    let fresh = "https://i123.fastpic.org/big/refreshed.jpg"
    try finish(requests.last!, with: fresh)
    let refreshedURL = await refreshed.value
    precondition(refreshedURL?.absoluteString == fresh)
    covers.discard(URL(string: url)!, for: topic)
    let stillCached = await covers.resolve(topic)
    precondition(stillCached?.absoluteString == fresh && requests.count == beforeRetry + 1)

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
