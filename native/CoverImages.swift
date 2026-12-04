import Foundation
import ImageIO
import UniformTypeIdentifiers

// The helper selects public artwork for the recording before it reaches the UI.
enum CoverAddress {
  static func url(_ value: String?) -> URL? {
    guard let value, let url = URL(string: value), isHTTPS(url) else { return nil }
    return url
  }

  private static func isHTTPS(_ url: URL) -> Bool {
    guard let parts = URLComponents(url: url, resolvingAgainstBaseURL: false) else { return false }
    return parts.scheme?.lowercased() == "https" && parts.host?.isEmpty == false
      && parts.user == nil && parts.password == nil && (parts.port == nil || parts.port == 443)
  }

  // The NNM image cache can be unavailable even while the original file is online.
  static func nnmOriginal(for url: URL) -> URL? {
    guard isHTTPS(url), let parts = URLComponents(url: url, resolvingAgainstBaseURL: false),
      parts.host == "nnmstatic.win", parts.port == nil,
      parts.percentEncodedPath == "/forum/image.php", parts.fragment == nil,
      let items = parts.queryItems, items.count == 1, items[0].name == "link",
      let value = items[0].value, let original = URLComponents(string: value)
    else { return nil }
    return publicImage(original)
  }

  static func fastpicMirror(for url: URL) -> URL? {
    guard isHTTPS(url), var parts = URLComponents(url: url, resolvingAgainstBaseURL: false),
      let host = parts.host?.lowercased(), host.hasSuffix(".fastpic.ru"),
      publicImage(parts) != nil
    else { return nil }
    parts.host = String(host.dropLast(2)) + "org"
    return parts.url
  }

  static func isFastpicFile(_ url: URL) -> Bool {
    guard isHTTPS(url), let parts = URLComponents(url: url, resolvingAgainstBaseURL: false),
      let host = parts.host?.lowercased(), host.hasSuffix(".fastpic.org") || host.hasSuffix(".fastpic.ru")
    else { return false }
    return publicImage(parts) != nil
  }

  private static func publicImage(_ parts: URLComponents) -> URL? {
    var original = parts
    guard
      original.scheme == "https" || original.scheme == "http", original.user == nil,
      original.password == nil, original.port == nil, original.query == nil, original.fragment == nil,
      let host = original.host,
      !original.path.components(separatedBy: "/").contains(where: { $0 == "." || $0 == ".." }),
      original.path.rangeOfCharacter(from: CharacterSet(charactersIn: "\\?#%").union(.controlCharacters)) == nil
    else { return nil }
    let isFastpic = host.range(
      of: #"\Ai[0-9]+\.fastpic\.(?:org|ru)\z"#, options: [.regularExpression, .caseInsensitive]) != nil
    let isImageban = host.range(
      of: #"\Ai[0-9]+\.imageban\.ru\z"#, options: [.regularExpression, .caseInsensitive]) != nil
    guard (isFastpic && (original.path.hasPrefix("/big/") || original.path.hasPrefix("/thumb/")))
      || (isImageban && original.path.hasPrefix("/out/"))
    else { return nil }
    original.scheme = "https"
    guard let address = original.url,
      ["jpg", "jpeg", "png", "webp"].contains(address.pathExtension.lowercased())
    else { return nil }
    return address
  }

  static func allowsRedirect(from original: URL, to destination: URL) -> Bool {
    guard isHTTPS(destination), let from = original.host?.lowercased(),
      let to = destination.host?.lowercased()
    else { return false }
    func archiveHost(_ host: String) -> Bool {
      host == "archive.org" || host.hasSuffix(".archive.org")
    }
    return from == to || (archiveHost(from) && archiveHost(to))
  }
}

private final class CoverRedirects: NSObject, URLSessionTaskDelegate {
  func urlSession(
    _ session: URLSession, task: URLSessionTask,
    willPerformHTTPRedirection response: HTTPURLResponse,
    newRequest request: URLRequest, completionHandler: @escaping (URLRequest?) -> Void
  ) {
    guard let from = task.originalRequest?.url, let to = request.url,
      CoverAddress.allowsRedirect(from: from, to: to)
    else { return completionHandler(nil) }
    completionHandler(request)
  }
}

actor CoverImages {
  static let shared = CoverImages()
  private let cache = NSCache<NSURL, CGImage>()
  private let session: URLSession
  private typealias ImageTask = Task<CGImage?, Error>
  private var loading: [URL: (task: ImageTask, viewers: Int)] = [:]
  private let byteLimit = 4 * 1024 * 1024

  init(configuration: URLSessionConfiguration = .ephemeral) {
    configuration.httpCookieStorage = nil
    configuration.httpShouldSetCookies = false
    configuration.urlCredentialStorage = nil
    configuration.urlCache = nil
    configuration.timeoutIntervalForResource = 15
    configuration.httpMaximumConnectionsPerHost = 4
    session = URLSession(
      configuration: configuration, delegate: CoverRedirects(), delegateQueue: nil)
    cache.totalCostLimit = 50 * 1024 * 1024
  }

  func image(for url: URL) async throws -> CGImage? {
    try Task.checkCancellation()
    if let image = cache.object(forKey: url as NSURL) { return image }

    let task: ImageTask
    if let active = loading[url] {
      task = active.task
      loading[url]?.viewers += 1
    } else {
      task = Task { try await download(url) }
      loading[url] = (task, 1)
    }
    defer { if loading[url]?.task == task { loading[url] = nil } }
    return try await withTaskCancellationHandler {
      let image = try await task.value
      try Task.checkCancellation()
      return image
    } onCancel: {
      Task { await self.removeViewer(for: url, task: task) }
    }
  }

  #if COVER_IMAGE_TESTS
    func viewerCount(for url: URL) -> Int { loading[url]?.viewers ?? 0 }
  #endif

  private func removeViewer(for url: URL, task: ImageTask) {
    guard let active = loading[url], active.task == task else { return }
    if active.viewers == 1 {
      loading[url] = nil
      task.cancel()
    } else {
      loading[url]?.viewers -= 1
    }
  }

  private func download(_ url: URL) async throws -> CGImage? {
    let preferred = CoverAddress.fastpicMirror(for: url) ?? url
    let fallback = preferred == url ? CoverAddress.nnmOriginal(for: url) : url
    let image: CGImage?
    if let fallback {
      if let poster = try? await fetch(preferred) {
        image = poster
      } else {
        image = try await fetch(fallback)
      }
    } else {
      image = try await fetch(preferred)
    }
    if let image {
      cache.setObject(image, forKey: url as NSURL, cost: image.bytesPerRow * image.height)
    }
    return image
  }

  private func fetch(_ url: URL) async throws -> CGImage? {
    let fastpic = CoverAddress.isFastpicFile(url)
    var request = URLRequest(url: url)
    if fastpic {
      request.timeoutInterval = 3
      request.setValue("identity", forHTTPHeaderField: "Accept-Encoding")
    }
    let prefix: FastpicPrefix?
    do {
      guard let (_, data) = try await read(request, retainFastpicPrefix: fastpic) else { return nil }
      return thumbnail(data)
    } catch let partial as FastpicPrefix {
      prefix = partial
    } catch let error as URLError where fastpic && Self.isInterrupted(error) {
      prefix = nil
    }

    // Some Fastpic servers send the headers and only the beginning of the file.
    try Task.checkCancellation()
    let data = try await withThrowingTaskGroup(of: Data?.self) { group in
      group.addTask { try await self.readRanges(url, prefix: prefix) }
      group.addTask {
        try await Task.sleep(for: .seconds(120))
        throw URLError(.timedOut)
      }
      defer { group.cancelAll() }
      return try await group.next() ?? nil
    }
    return data.flatMap(thumbnail)
  }

  private struct FastpicPrefix: Error {
    let data: Data
    let length: Int
    let validator: String
  }

  private static func isInterrupted(_ error: URLError) -> Bool {
    [.timedOut, .networkConnectionLost, .cannotConnectToHost].contains(error.code)
  }

  // Only a strong entity tag proves that independently fetched byte ranges belong together.
  private static func strongETag(_ http: HTTPURLResponse) -> String? {
    guard let tag = http.value(forHTTPHeaderField: "ETag"), tag.utf8.count >= 2,
      tag.utf8.first == 34, tag.utf8.last == 34,
      tag.utf8.dropFirst().dropLast().allSatisfy({ $0 == 33 || (35...126).contains($0) || $0 >= 128 })
    else { return nil }
    return tag
  }

  private func read(_ request: URLRequest, rangeLimit: Int? = nil, retainFastpicPrefix: Bool = false)
    async throws -> (HTTPURLResponse, Data)?
  {
    try Task.checkCancellation()
    let (bytes, response) = try await session.bytes(for: request)
    defer { bytes.task.cancel() }
    guard let http = response as? HTTPURLResponse else { return nil }
    let limit: Int
    switch http.statusCode {
    case 200: limit = byteLimit
    case 206:
      guard let rangeLimit else { return nil }
      limit = rangeLimit
    default: return nil
    }
    guard response.expectedContentLength <= limit else { return nil }
    return try await withTaskCancellationHandler {
      var data = Data()
      let encoding = http.value(forHTTPHeaderField: "Content-Encoding")?.lowercased()
      let identity = encoding == nil || encoding == "identity"
      do {
        for try await byte in bytes {
          guard data.count < limit else { return nil }
          data.append(byte)
        }
        try Task.checkCancellation()
        if identity, response.expectedContentLength >= 0, data.count != response.expectedContentLength {
          throw URLError(.networkConnectionLost)
        }
        return (http, data)
      } catch let error as URLError where retainFastpicPrefix && Self.isInterrupted(error) {
        try Task.checkCancellation()
        guard identity, !data.isEmpty, data.count < response.expectedContentLength,
          let validator = Self.strongETag(http)
        else { throw error }
        throw FastpicPrefix(data: data, length: Int(response.expectedContentLength), validator: validator)
      }
    } onCancel: {
      bytes.task.cancel()
    }
  }

  private func readRanges(_ url: URL, prefix: FastpicPrefix?) async throws -> Data? {
    // Larger range responses can stall at the same offset as a full-file transfer.
    let chunk = 8192
    var data = prefix?.data ?? Data()
    var total = prefix?.length
    var validator = prefix?.validator
    var retries = 0
    while data.count < (total ?? byteLimit) {
      let start = data.count
      let end = min(start + chunk, total ?? byteLimit) - 1
      var request = URLRequest(url: url, timeoutInterval: 5)
      request.setValue("identity", forHTTPHeaderField: "Accept-Encoding")
      request.setValue("bytes=\(start)-\(end)", forHTTPHeaderField: "Range")
      request.setValue(validator, forHTTPHeaderField: "If-Range")
      do {
        guard let (http, payload) = try await read(request, rangeLimit: chunk) else { return nil }
        // A server can ignore Range or send a complete new version in response to If-Range.
        if http.statusCode == 200 { return payload }
        let encoding = http.value(forHTTPHeaderField: "Content-Encoding")?.lowercased()
        guard encoding == nil || encoding == "identity",
          let header = http.value(forHTTPHeaderField: "Content-Range"),
          let suffix = header.split(separator: "/").last, let length = Int(suffix),
          length > start, length <= byteLimit, total == nil || total == length
        else { return nil }
        let last = min(end, length - 1)
        guard header == "bytes \(start)-\(last)/\(length)", payload.count <= last - start + 1
        else { return nil }
        guard payload.count == last - start + 1 else { throw URLError(.networkConnectionLost) }
        if start > 0 || last + 1 < length {
          guard let tag = Self.strongETag(http) else { return nil }
          if let validator, !validator.utf8.elementsEqual(tag.utf8) { return nil }
          validator = tag
        }
        total = length
        data.append(payload)
        retries = 0
      } catch let error as URLError where Self.isInterrupted(error) && retries < 2 {
        retries += 1
        try await Task.sleep(for: .milliseconds(200 * retries))
      }
    }
    return data
  }

  private func thumbnail(_ data: Data) -> CGImage? {
    guard let source = CGImageSourceCreateWithData(data as CFData, nil),
      let type = CGImageSourceGetType(source) as String?,
      [UTType.jpeg, .png, .webP, .gif].contains(where: { $0.identifier == type }),
      CGImageSourceGetStatus(source) == .statusComplete,
      let properties = CGImageSourceCopyPropertiesAtIndex(source, 0, nil) as? [CFString: Any],
      let width = properties[kCGImagePropertyPixelWidth] as? Int,
      let height = properties[kCGImagePropertyPixelHeight] as? Int,
      width > 0, height > 0, width <= 64_000_000 / height
    else { return nil }
    let options: [CFString: Any] = [
      kCGImageSourceCreateThumbnailFromImageAlways: true,
      kCGImageSourceCreateThumbnailWithTransform: true,
      kCGImageSourceShouldCacheImmediately: true,
      kCGImageSourceThumbnailMaxPixelSize: 256,
    ]
    return CGImageSourceCreateThumbnailAtIndex(source, 0, options as CFDictionary)
  }
}
