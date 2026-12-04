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
    try Task.checkCancellation()
    let (bytes, response) = try await session.bytes(from: url)
    defer { bytes.task.cancel() }
    guard let http = response as? HTTPURLResponse, http.statusCode == 200,
      response.expectedContentLength <= byteLimit
    else { return nil }

    var data = Data()
    for try await byte in bytes {
      guard data.count < byteLimit else { return nil }
      data.append(byte)
    }
    try Task.checkCancellation()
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
