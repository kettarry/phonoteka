import Darwin
import Foundation

// Only this object writes stdin. A single background reader preserves event order.
@MainActor
final class HelperClient {
  var onEvent: ((HelperEvent) -> Void)?
  var onDisconnect: ((String?) -> Void)?
  private var child: Process?
  private var input: FileHandle?
  private var shutdownReply: (() -> Void)?
  private var generation = UUID()

  func start() throws {
    guard child == nil else { return }
    let process = Process()
    let stdin = Pipe()
    let stdout = Pipe()
    guard let executable = Bundle.main.url(forAuxiliaryExecutable: "native-helper") else {
      throw CocoaError(.fileNoSuchFile)
    }
    process.executableURL = executable
    let arguments = CommandLine.arguments
    var explicitProfile: String?
    if let i = arguments.firstIndex(of: "--profile") {
      guard arguments.indices.contains(i + 1), arguments[i + 1].hasPrefix("/") else {
        throw CocoaError(.fileReadInvalidFileName)
      }
      explicitProfile = arguments[i + 1]
    }
    if arguments.contains("--fixture") {
      process.arguments = ["--fixture"] + (explicitProfile.map { ["--profile", $0] } ?? [])
    } else {
      let profile: URL
      if let explicitProfile {
        profile = URL(fileURLWithPath: explicitProfile, isDirectory: true)
      } else {
        profile = try FileManager.default.url(
          for: .applicationSupportDirectory, in: .userDomainMask,
          appropriateFor: nil, create: false
        ).appendingPathComponent("Фонотека", isDirectory: true)
      }
      guard let resources = Bundle.main.resourceURL else { throw CocoaError(.fileNoSuchFile) }
      process.arguments = ["--profile", profile.path, "--resources", resources.path]
    }
    process.standardInput = stdin
    process.standardOutput = stdout
    process.standardError = FileHandle.standardError
    _ = fcntl(stdin.fileHandleForWriting.fileDescriptor, F_SETNOSIGPIPE, 1)
    let token = UUID()
    generation = token
    try process.run()
    child = process
    input = stdin.fileHandleForWriting
    let reader = stdout.fileHandleForReading
    DispatchQueue.global(qos: .userInitiated).async { [weak self] in
      var failure: String?
      do {
        try Self.readEvents(from: reader) { event in
          DispatchQueue.main.async { [weak self] in
            guard let self, self.generation == token else { return }
            self.onEvent?(event)
          }
        }
      } catch {
        failure = "Несовместимый или повреждённый ответ поиска. Перезапустите помощник."
      }
      // A child can close stdout while it is still waiting for a request.
      // Closing our input starts cooperative cancellation and cleanup in both cases.
      DispatchQueue.main.async { [weak self] in
        guard let self, self.generation == token else { return }
        self.disconnect()
      }
      // Preserve the last startup error from the reader before reporting EOF.
      process.waitUntilExit()
      let reason = failure
      DispatchQueue.main.async { [weak self] in
        guard let self, self.generation == token else { return }
        self.child = nil
        self.input = nil
        if let reply = self.shutdownReply {
          self.shutdownReply = nil
          reply()
        } else {
          self.onDisconnect?(reason)
        }
      }
    }
  }

  nonisolated static func readEvents(from handle: FileHandle, receive: (HelperEvent) -> Void) throws
  {
    var buffer = Data()
    let decoder = JSONDecoder()
    let limit = 2 * 1024 * 1024
    // FileHandle.read(upToCount:) on macOS waits for the full count or EOF.
    // read(2) delivers each short frame while the helper keeps stdout open.
    var chunk = [UInt8](repeating: 0, count: 8192)
    while true {
      let count = chunk.withUnsafeMutableBytes {
        Darwin.read(handle.fileDescriptor, $0.baseAddress, $0.count)
      }
      if count < 0 {
        if errno == EINTR { continue }
        throw POSIXError(POSIXErrorCode(rawValue: errno) ?? .EIO)
      }
      if count == 0 { break }
      buffer.append(contentsOf: chunk.prefix(count))
      while let newline = buffer.firstIndex(of: 10) {
        guard buffer.distance(from: buffer.startIndex, to: newline) <= limit else {
          throw CocoaError(.fileReadTooLarge)
        }
        let event = try decoder.decode(HelperEvent.self, from: buffer[..<newline])
        guard event.v == 1 else { throw CocoaError(.fileReadCorruptFile) }
        receive(event)
        buffer.removeSubrange(...newline)
      }
      guard buffer.count <= limit else { throw CocoaError(.fileReadTooLarge) }
    }
    if !buffer.isEmpty { throw CocoaError(.fileReadCorruptFile) }
  }

  func send(_ request: HelperRequest) throws {
    guard let input else { throw CocoaError(.fileWriteUnknown) }
    var data = try JSONEncoder().encode(request)
    data.append(10)
    try input.write(contentsOf: data)
  }

  func disconnect() {
    try? input?.close()
    input = nil
  }

  func shutdown(_ reply: @escaping () -> Void) -> Bool {
    guard child != nil else { return false }
    shutdownReply = reply
    disconnect()
    return true
  }
}

// A row and its open detail can be watching the same topic. Limit metadata
// work separately so scrolling cannot occupy the helper's search/save slots.
@MainActor
final class CatalogCoverRequests {
  private struct Pending {
    let requestID = UUID().uuidString
    var viewers: [UUID: CheckedContinuation<URL?, Never>] = [:]
  }

  private let send: (HelperRequest) -> Void
  private var pending: [CoverTopic: Pending] = [:]
  private var queue: [CoverTopic] = []
  private var running: [String: CoverTopic] = [:]
  private let cache = NSCache<NSString, NSURL>()

  init(send: @escaping (HelperRequest) -> Void) {
    self.send = send
    cache.countLimit = 1024
  }

  func resolve(_ topic: CoverTopic) async -> URL? {
    guard !Task.isCancelled else { return nil }
    if let url = cache.object(forKey: topic.cacheKey) { return url as URL }
    let viewer = UUID()
    return await withTaskCancellationHandler {
      await withCheckedContinuation { continuation in
        if pending[topic] == nil { queue.append(topic) }
        pending[topic, default: Pending()].viewers[viewer] = continuation
        pump()
      }
    } onCancel: {
      Task { @MainActor in self.cancel(topic, viewer: viewer) }
    }
  }

  private func pump() {
    while running.count < 3, !queue.isEmpty {
      let topic = queue.removeFirst()
      guard let job = pending[topic] else { continue }
      running[job.requestID] = topic
      send(HelperRequest(id: job.requestID, op: "cover", source: topic.source, item: topic.id))
    }
  }

  private func cancel(_ topic: CoverTopic, viewer: UUID) {
    guard let waiter = pending[topic]?.viewers.removeValue(forKey: viewer) else { return }
    waiter.resume(returning: nil)
    guard let job = pending[topic], job.viewers.isEmpty else { return }
    pending[topic] = nil
    queue.removeAll { $0 == topic }
    if running[job.requestID] != nil {
      // The helper still owns this slot until it acknowledges cancellation.
      send(HelperRequest(id: job.requestID, op: "cancel"))
    }
  }

  func discard(_ url: URL, for topic: CoverTopic) {
    if cache.object(forKey: topic.cacheKey) == url as NSURL {
      cache.removeObject(forKey: topic.cacheKey)
    }
  }

  func receive(_ event: HelperEvent) -> Bool {
    guard let id = event.id, let topic = running.removeValue(forKey: id) else { return false }
    if pending[topic]?.requestID == id, let job = pending.removeValue(forKey: topic) {
      let url = event.type == "done" ? event.coverURL.flatMap(URL.init(string:)) : nil
      if let url { cache.setObject(url as NSURL, forKey: topic.cacheKey) }
      for waiter in job.viewers.values { waiter.resume(returning: url) }
    }
    pump()
    return true
  }

  func disconnect() {
    let jobs = pending.values
    pending.removeAll()
    running.removeAll()
    queue.removeAll()
    for job in jobs {
      for waiter in job.viewers.values { waiter.resume(returning: nil) }
    }
  }
}

struct CoverTopic: Hashable {
  let source: String
  let id: String
  fileprivate var cacheKey: NSString { (source + "/" + id) as NSString }
}
