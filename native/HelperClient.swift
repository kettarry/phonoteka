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
