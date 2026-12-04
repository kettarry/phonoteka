import Foundation
import ImageIO

private final class ArtworkProtocol: URLProtocol {
  static let url = URL(string: "https://librivox.org/example.png")!
  static let png = Data(
    base64Encoded:
      "iVBORw0KGgoAAAANSUhEUgAAAgAAAAEAAQAAAADt6/PKAAAAJ0lEQVR4nO3BMQEAAADCoPVPbQwfoAAAAAAAAAAAAAAAAAAAAAC+BkEAAAEzdxBdAAAAAElFTkSuQmCC"
  )!
  // Access to responses and counts is confined to this queue.
  static let queue = DispatchQueue(label: "cover-fixture")
  static var requests: [URL: Int] = [:]
  static let releaseShared = DispatchSemaphore(value: 0)
  static let stopped = DispatchSemaphore(value: 0)

  override class func canInit(with request: URLRequest) -> Bool { true }
  override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }

  override func startLoading() {
    let url = request.url!
    let count = Self.queue.sync {
      Self.requests[url, default: 0] += 1
      return Self.requests[url]!
    }
    if url.lastPathComponent == "cancel" && count == 1 { return }
    if url.lastPathComponent == "shared" {
      _ = Self.releaseShared.wait(timeout: .now() + 2)
    }
    let status = url.lastPathComponent == "retry" && count == 1 ? 503 : 200
    var data = Self.png
    if url.lastPathComponent == "broken" { data = Data("invalid".utf8) }
    if url.lastPathComponent == "unbounded" {
      data.append(Data(repeating: 0, count: 4 * 1024 * 1024))
    }
    var headers = ["Content-Type": "image/png"]
    if url.lastPathComponent == "large" { headers["Content-Length"] = "5000000" }
    let response = HTTPURLResponse(
      url: url, statusCode: status, httpVersion: nil, headerFields: headers)!
    client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .allowed)
    client?.urlProtocol(self, didLoad: data)
    client?.urlProtocolDidFinishLoading(self)
  }
  override func stopLoading() {
    if request.url?.lastPathComponent == "cancel" { Self.stopped.signal() }
  }
}

@main
struct CoverImagesTests {
  static func main() async throws {
    let url = ArtworkProtocol.url
    precondition(CoverAddress.url(nil) == nil)
    precondition(CoverAddress.url("https://user@example.com/cover.jpg") == nil)
    precondition(CoverAddress.url("file:///tmp/cover.jpg") == nil)
    precondition(CoverAddress.url(url.absoluteString) == url)
    precondition(CoverAddress.allowsRedirect(from: url, to: url))
    for value in [
      "https://other.example/x", "http://librivox.org/x", "https://librivox.org:8443/x",
    ] {
      precondition(!CoverAddress.allowsRedirect(from: url, to: URL(string: value)!))
    }
    let archive = URL(string: "https://archive.org/download/book/cover.jpg")!
    precondition(
      CoverAddress.allowsRedirect(
        from: archive, to: URL(string: "https://ia801.archive.org/book.jpg")!))
    precondition(
      !CoverAddress.allowsRedirect(
        from: archive, to: URL(string: "https://notarchive.org/book.jpg")!))

    let config = URLSessionConfiguration.ephemeral
    config.protocolClasses = [ArtworkProtocol.self]
    let images = CoverImages(configuration: config)
    precondition(
      config.urlCache == nil && config.httpCookieStorage == nil
        && config.urlCredentialStorage == nil)
    let first = try await images.image(for: url)
    precondition(first?.width == 256 && first?.height == 128)
    let cached = try await images.image(for: url)
    precondition(
      cached === first && ArtworkProtocol.queue.sync { ArtworkProtocol.requests[url] } == 1)
    let sharedURL = url.appendingPathComponent("shared")
    let row = Task { try await images.image(for: sharedURL) }
    let detail = Task { try await images.image(for: sharedURL) }
    // Hold the response open while both views request it, then dismiss the detail.
    let deadline = ContinuousClock.now + .seconds(2)
    while await images.viewerCount(for: sharedURL) < 2 {
      precondition(ContinuousClock.now < deadline, "Не запустилась загрузка обложки")
      try await Task.sleep(for: .milliseconds(1))
    }
    detail.cancel()
    ArtworkProtocol.releaseShared.signal()
    let rowImage = try await row.value
    precondition(
      rowImage != nil && ArtworkProtocol.queue.sync { ArtworkProtocol.requests[sharedURL] } == 1)
    do {
      _ = try await detail.value
      preconditionFailure("Закрытая карточка получила обложку")
    } catch is CancellationError {}

    let cancelURL = url.appendingPathComponent("cancel")
    let lastViewer = Task { try await images.image(for: cancelURL) }
    let cancelDeadline = ContinuousClock.now + .seconds(2)
    while ArtworkProtocol.queue.sync(execute: { ArtworkProtocol.requests[cancelURL] }) == nil {
      precondition(ContinuousClock.now < cancelDeadline)
      try await Task.sleep(for: .milliseconds(1))
    }
    lastViewer.cancel()
    let cancelled = await lastViewer.result
    guard case .failure = cancelled else { preconditionFailure("Загрузка не отменилась") }
    precondition(ArtworkProtocol.stopped.wait(timeout: .now() + 2) == .success)
    let reopened = try await images.image(for: cancelURL)
    precondition(
      reopened != nil && ArtworkProtocol.queue.sync { ArtworkProtocol.requests[cancelURL] } == 2)

    for name in ["broken", "large", "unbounded", "retry"] {
      let result = try await images.image(for: url.appendingPathComponent(name))
      precondition(result == nil)
    }
    let retry = try await images.image(for: url.appendingPathComponent("retry"))
    precondition(retry != nil)
    print(
      "Проверены декодирование, кеш в памяти, перенаправления, ошибки и повторная загрузка обложек."
    )
  }
}
