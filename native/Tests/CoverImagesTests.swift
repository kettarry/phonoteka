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
    if (url.lastPathComponent == "cancel" || CoverAddress.nnmOriginal(for: url)?.lastPathComponent == "cancel.jpg")
      && count == 1 { return }
    if url.lastPathComponent == "shared" {
      _ = Self.releaseShared.wait(timeout: .now() + 2)
    }
    let missingPoster = CoverAddress.nnmOriginal(for: url)?.lastPathComponent == "missing.jpg"
    let missingMirror = url.host == "i77.fastpic.org" && url.lastPathComponent == "legacy.jpg"
    let status = (url.lastPathComponent == "retry" && count == 1) || missingPoster || missingMirror ? 503 : 200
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

// A genuine PNG with enough pixel data to span multiple 8 KiB ranges.
private final class RangeProtocol: URLProtocol {
  static let png = makePNG(width: 96, height: 64)
  static let largePNG = makePNG(width: 384, height: 256)
  private static func makePNG(width: Int, height: Int) -> Data {
    var seed: UInt32 = 1
    let pixels = Data((0..<(width * height * 3)).map { _ in
      seed = seed &* 1664525 &+ 1013904223
      return UInt8(truncatingIfNeeded: seed >> 24)
    })
    let provider = CGDataProvider(data: pixels as CFData)!
    let image = CGImage(width: width, height: height, bitsPerComponent: 8, bitsPerPixel: 24,
      bytesPerRow: width * 3, space: CGColorSpaceCreateDeviceRGB(), bitmapInfo: [],
      provider: provider, decode: nil, shouldInterpolate: false, intent: .defaultIntent)!
    let encoded = NSMutableData()
    let destination = CGImageDestinationCreateWithData(encoded, "public.png" as CFString, 1, nil)!
    CGImageDestinationAddImage(destination, image, nil)
    precondition(CGImageDestinationFinalize(destination) && encoded.length > 16384)
    return encoded as Data
  }
  static let queue = DispatchQueue(label: "range-fixture")
  static var requests: [URL: [URLRequest]] = [:]
  static let stopped = DispatchSemaphore(value: 0)

  override class func canInit(with request: URLRequest) -> Bool { true }
  override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }

  override func startLoading() {
    let url = request.url!
    let name = url.lastPathComponent
    let attempt = Self.queue.sync {
      let range = request.value(forHTTPHeaderField: "Range")
      Self.requests[url, default: []].append(request)
      return Self.requests[url]!.filter { $0.value(forHTTPHeaderField: "Range") == range }.count
    }
    guard let range = request.value(forHTTPHeaderField: "Range") else {
      if ["prefix.jpg", "changed-prefix.jpg", "unvalidated-prefix.jpg"].contains(name) {
        var fields = ["Content-Length": String(Self.png.count)]
        if name != "unvalidated-prefix.jpg" { fields["ETag"] = #""original""# }
        send(200, fields, Self.png.prefix(14796), timeOutAfterBody: name == "prefix.jpg")
      } else if name == "short.jpg" {
        send(200, ["Content-Length": String(Self.png.count)], Self.png.prefix(100))
      } else {
        client?.urlProtocol(self, didFailWithError: URLError(.timedOut))
      }
      return
    }
    let offsets = range.dropFirst("bytes=".count).split(separator: "-").map { Int($0)! }
    let file = name == "large-success.jpg" ? Self.largePNG : Self.png
    let start = offsets[0], end = min(offsets[1], file.count - 1)
    if name == "large-success.jpg" && offsets[1] - start + 1 > 8192 {
      client?.urlProtocol(self, didFailWithError: URLError(.networkConnectionLost))
      return
    }
    if name == "unreachable.jpg" || name == "interrupted.jpg" && attempt == 1 {
      client?.urlProtocol(self, didFailWithError: URLError(.timedOut))
      return
    }
    if name == "cancel.jpg" && start > 0 { return }
    if name == "ignored.jpg" || name == "replaced.jpg" && start > 0 {
      send(200, [:], ArtworkProtocol.png)
      return
    }
    var length = file.count
    if name == "oversized.jpg" { length = 4 * 1024 * 1024 + 1 }
    if name == "length.jpg" && start > 0 { length += 1 }
    let declaredStart = name == "offset.jpg" && start > 0 ? start - 1 : start
    var fields = ["Content-Range": "bytes \(declaredStart)-\(end)/\(length)", "ETag": #""original""#]
    var payload = file.subdata(in: start..<(end + 1))
    switch name {
    case "changed.jpg" where start > 0, "changed-prefix.jpg": fields["ETag"] = #""new""#
    case "equivalent-tags.jpg": fields["ETag"] = start == 0 ? #""K""# : #""K""#
    case "weak.jpg": fields["ETag"] = #"W/"original""#
    case "missing.jpg" where start > 0: fields["ETag"] = nil
    case "truncated.jpg" where start > 0: payload.removeLast()
    case "short-range.jpg" where start > 0 && attempt == 1: payload.removeLast()
    case "compressed.jpg": fields["Content-Encoding"] = "gzip"
    default: break
    }
    send(206, fields, payload)
  }

  private func send(_ status: Int, _ headers: [String: String], _ payload: Data, timeOutAfterBody: Bool = false) {
    let response = HTTPURLResponse(url: request.url!, statusCode: status,
      httpVersion: "HTTP/1.1", headerFields: headers)!
    client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
    client?.urlProtocol(self, didLoad: payload)
    if timeOutAfterBody {
      // Give URLSession time to deliver the bytes before interrupting the open response.
      Self.queue.asyncAfter(deadline: .now() + .milliseconds(200)) {
        self.client?.urlProtocol(self, didFailWithError: URLError(.timedOut))
      }
    } else {
      client?.urlProtocolDidFinishLoading(self)
    }
  }

  override func stopLoading() {
    if request.url?.lastPathComponent == "cancel.jpg",
      request.value(forHTTPHeaderField: "If-Range") != nil { Self.stopped.signal() }
  }
}

@main
struct CoverImagesTests {
  private static func checkRanges() async throws {
    let config = URLSessionConfiguration.ephemeral
    config.protocolClasses = [RangeProtocol.self]
    let images = CoverImages(configuration: config)
    let base = URL(string: "https://i129.fastpic.org/big/2026/")!
    let firstChunk = "bytes=0-8191"
    for name in ["large-success.jpg", "recovered.jpg", "short.jpg", "ignored.jpg", "replaced.jpg",
      "prefix.jpg", "unvalidated-prefix.jpg", "interrupted.jpg", "short-range.jpg"] {
      let url = base.appendingPathComponent(name)
      let image = try await images.image(for: url)
      let fullReplacement = name == "ignored.jpg" || name == "replaced.jpg"
      precondition(image?.width == (fullReplacement || name == "large-success.jpg" ? 256 : 96), name)
      let requests = RangeProtocol.queue.sync { RangeProtocol.requests[url]! }
      precondition(requests[0].value(forHTTPHeaderField: "Range") == nil)
      precondition(requests.allSatisfy { $0.value(forHTTPHeaderField: "Accept-Encoding") == "identity" })
      if name == "prefix.jpg" {
        precondition(requests.count == 2 && requests[1].value(forHTTPHeaderField: "Range")
          == "bytes=14796-\(RangeProtocol.png.count - 1)")
        precondition(requests[1].value(forHTTPHeaderField: "If-Range") == #""original""#)
        continue
      }
      precondition(requests[1].value(forHTTPHeaderField: "Range") == firstChunk)
      precondition(requests[1].value(forHTTPHeaderField: "If-Range") == nil)
      if !fullReplacement {
        if name == "large-success.jpg" {
          let parts = (RangeProtocol.largePNG.count + 8191) / 8192
          precondition(parts > 24 && requests.count == 1 + parts)
        } else if name == "interrupted.jpg" || name == "short-range.jpg" {
          // A timeout before headers or a truncated 206 retries the same offset.
          var expected: [String] = []
          for start in stride(from: 0, to: RangeProtocol.png.count, by: 8192) {
            let end = min(start + 8192, RangeProtocol.png.count) - 1
            let range = "bytes=\(start)-\(end)"
            expected.append(range)
            if name == "interrupted.jpg" || start > 0 { expected.append(range) }
          }
          precondition(requests.dropFirst().compactMap { $0.value(forHTTPHeaderField: "Range") } == expected)
        } else {
          precondition(requests.count == 1 + (RangeProtocol.png.count + 8191) / 8192)
        }
        precondition(requests.dropFirst().filter { $0.value(forHTTPHeaderField: "Range") != firstChunk }.allSatisfy {
          $0.value(forHTTPHeaderField: "If-Range") == #""original""#
        })
      }
    }
    for name in ["oversized.jpg", "unreachable.jpg", "offset.jpg", "length.jpg", "weak.jpg",
      "changed.jpg", "changed-prefix.jpg", "equivalent-tags.jpg", "missing.jpg", "truncated.jpg", "compressed.jpg"] {
      let url = base.appendingPathComponent(name)
      let image = try? await images.image(for: url)
      precondition(image == nil, name)
      let attempts = RangeProtocol.queue.sync { RangeProtocol.requests[url]!.count }
      if name == "unreachable.jpg" || name == "truncated.jpg" {
        precondition(attempts == (name == "unreachable.jpg" ? 4 : 5), name)
      } else {
        precondition(attempts <= 3, name)
      }
    }
    let url = base.appendingPathComponent("cancel.jpg")
    let task = Task { try await images.image(for: url) }
    let deadline = ContinuousClock.now + .seconds(2)
    while RangeProtocol.queue.sync(execute: { (RangeProtocol.requests[url]?.count ?? 0) < 3 }) {
      precondition(ContinuousClock.now < deadline, "Не начался второй диапазон")
      try await Task.sleep(for: .milliseconds(1))
    }
    task.cancel()
    guard case .failure = await task.result else { preconditionFailure("Запрос не отменился") }
    precondition(RangeProtocol.stopped.wait(timeout: .now() + 2) == .success)
    precondition(RangeProtocol.queue.sync { RangeProtocol.requests[url]!.count == 3 })
  }

  static func main() async throws {
    try await checkRanges()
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
    func wrapper(_ original: String) -> URL {
      var parts = URLComponents(string: "https://nnmstatic.win/forum/image.php")!
      parts.queryItems = [URLQueryItem(name: "link", value: original)]
      return parts.url!
    }
    for value in [
      "https://i4.fastpic.org.evil.test/big/a.jpg", "https://user@i4.fastpic.org/big/a.jpg",
      "https://i4.fastpic.org/big/../a.jpg", "https://i4.fastpic.org/big/a.jpg?key=private",
    ] {
      precondition(CoverAddress.nnmOriginal(for: wrapper(value)) == nil)
    }
    for name in ["legacy.jpg", "available.jpg"] {
      let legacy = URL(string: "https://i77.fastpic.ru/big/2016/" + name)!
      let mirror = URL(string: "https://i77.fastpic.org/big/2016/" + name)!
      precondition(CoverAddress.fastpicMirror(for: legacy) == mirror)
      let image = try await images.image(for: legacy)
      let counts = ArtworkProtocol.queue.sync { ArtworkProtocol.requests }
      precondition(image != nil && counts[mirror] == 1 && (counts[legacy] ?? 0) == (name == "legacy.jpg" ? 1 : 0))
    }
    precondition(CoverAddress.fastpicMirror(for: URL(string: "https://evil.fastpic.ru/big/a.jpg")!) == nil)
    precondition(CoverAddress.fastpicMirror(for: URL(string: "https://i5.fastpic.ru/other/a.jpg")!) == nil)
    let historical = wrapper("http://i4.fastpic.org/big/2010/book.jpg")
    precondition(CoverAddress.nnmOriginal(for: historical)?.scheme == "https")
    let imageban = wrapper("https://i6.imageban.ru/out/2026/12/book.webp")
    precondition(CoverAddress.nnmOriginal(for: imageban)?.host == "i6.imageban.ru")
    precondition(CoverAddress.nnmOriginal(for: wrapper("https://i1.imageban.ru/account/photo.jpg")) == nil)
    precondition(CoverAddress.nnmOriginal(for: wrapper("https://a.radikal.ru/a41/2101/44/book.jpg")) == nil)
    for name in ["poster.jpg", "missing.jpg"] {
      let original = URL(string: "https://i4.fastpic.org/big/2010/" + name)!
      let nnm = wrapper(original.absoluteString)
      precondition(CoverAddress.nnmOriginal(for: nnm) == original)
      let image = try await images.image(for: nnm)
      let cached = try await images.image(for: nnm)
      precondition(image != nil && cached === image)
      let counts = ArtworkProtocol.queue.sync { ArtworkProtocol.requests }
      precondition(counts[nnm] == 1 && (counts[original] ?? 0) == (name == "missing.jpg" ? 1 : 0))
    }
    let cancelledPoster = URL(string: "https://i4.fastpic.org/big/2010/cancel.jpg")!
    let proxy = wrapper(cancelledPoster.absoluteString)
    let obsolete = Task { try await images.image(for: proxy) }
    let started = ContinuousClock.now + .seconds(2)
    while ArtworkProtocol.queue.sync(execute: { ArtworkProtocol.requests[proxy] }) == nil {
      precondition(ContinuousClock.now < started)
      try await Task.sleep(for: .milliseconds(1))
    }
    obsolete.cancel()
    guard case .failure = await obsolete.result else {
      preconditionFailure("После отмены запрос к кэшу должен завершиться")
    }
    precondition(ArtworkProtocol.queue.sync { ArtworkProtocol.requests[cancelledPoster] } == nil)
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
