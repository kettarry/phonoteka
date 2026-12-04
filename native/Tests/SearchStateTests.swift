import Foundation

@main
struct SearchStateTests {
  static func main() throws {
    let decoder = JSONDecoder()
    func event(_ json: String) throws -> HelperEvent {
      try decoder.decode(HelperEvent.self, from: Data(json.utf8))
    }
    var state = SearchState()
    state.begin(id: "first")
    state.begin(id: "second")
    let old = try event(
      #"{"v":1,"id":"first","type":"results","source":"late","items":[{"id":"a","title":"Старая книга"}]}"#
    )
    state.receive(old)
    precondition(state.rows.isEmpty)
    let first = try event(
      #"{"v":1,"id":"second","type":"results","source":"A","items":[{"id":"b","title":"Первая книга","filename":"book.zip"}]}"#
    )
    state.receive(first)
    precondition(state.activeID == "second" && state.selectedID == "b")
    state.receive(
      try event(
        #"{"v":1,"id":"second","type":"results","source":"B","items":[{"id":"c","title":"Вторая книга"}]}"#
      ))
    precondition(state.rows.map(\.id) == ["b", "c"] && state.selectedID == "b")
    state.stop()
    state.receive(first)
    precondition(state.rows.count == 2 && state.activeID == nil)
    state.begin(id: "third")
    state.receive(try event(#"{"v":1,"id":"third","type":"error","message":"Ошибка источника"}"#))
    precondition(state.activeID == nil && state.status == "Ошибка источника")
    try checkProtocol()
    print("Проверены частичная выдача, выбор, отмена, запоздалый ответ и ошибка.")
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
