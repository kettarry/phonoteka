import Darwin
import Foundation

// Only this object writes stdin. A single background reader preserves event order.
@MainActor
final class HelperClient {
  var onEvent: ((HelperEvent) -> Void)?
  var onDisconnect: (() -> Void)?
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
    process.arguments = CommandLine.arguments.contains("--fixture") ? ["--fixture"] : []
    process.standardInput = stdin
    process.standardOutput = stdout
    process.standardError = FileHandle.standardError
    _ = fcntl(stdin.fileHandleForWriting.fileDescriptor, F_SETNOSIGPIPE, 1)
    let token = UUID()
    generation = token
    process.terminationHandler = { [weak self] _ in
      DispatchQueue.main.async {
        guard let self, self.generation == token else { return }
        self.child = nil
        self.input = nil
        if let reply = self.shutdownReply {
          self.shutdownReply = nil
          reply()
        } else {
          self.onDisconnect?()
        }
      }
    }
    try process.run()
    child = process
    input = stdin.fileHandleForWriting
    let reader = stdout.fileHandleForReading
    DispatchQueue.global(qos: .userInitiated).async { [weak self] in
      do {
        try Self.readEvents(from: reader) { event in
          DispatchQueue.main.async { [weak self] in
            guard let self, self.generation == token, self.child != nil else { return }
            self.onEvent?(event)
          }
        }
      } catch {
        DispatchQueue.main.async { [weak self] in
          guard let self, self.generation == token else { return }
          self.disconnect()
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
