import AppKit
import SwiftUI

struct LibraryAccent: ShapeStyle {
  func resolve(in environment: EnvironmentValues) -> Color {
    if environment.colorScheme == .dark {
      return environment.colorSchemeContrast == .increased
        ? Color(red: 0.79, green: 0.98, blue: 0.83) : Color(red: 0.66, green: 0.84, blue: 0.71)
    }
    return environment.colorSchemeContrast == .increased
      ? Color(red: 0.06, green: 0.22, blue: 0.16) : Color(red: 0.14, green: 0.35, blue: 0.26)
  }
}

private final class LoadedCover: ObservableObject {
  @Published var artwork: (key: BookCoverKey, image: CGImage)?
}

private struct BookCoverKey: Equatable {
  let url: URL?
  let topic: CoverTopic?
}

private struct CoverArtwork<Content: View>: View {
  let book: Recording
  let requests: CatalogCoverRequests
  @ViewBuilder let content: (CGImage?) -> Content
  @StateObject private var loaded = LoadedCover()

  var body: some View {
    let key = BookCoverKey(url: CoverAddress.url(book.coverURL), topic: book.coverTopic)
    content(loaded.artwork?.key == key ? loaded.artwork?.image : nil)
      .task(id: key) { [key] in
        var image: CGImage?
        if let url = key.url {
          image = try? await CoverImages.shared.image(for: url)
        }
        guard !Task.isCancelled else { return }
        if image == nil, let topic = key.topic,
          let url = CoverAddress.url(await requests.resolve(topic)?.absoluteString),
          !Task.isCancelled {
          if url != key.url { image = try? await CoverImages.shared.image(for: url) }
          if image == nil && !Task.isCancelled { requests.discard(url, for: topic) }
        }
        guard !Task.isCancelled else { return }
        loaded.artwork = image.map { (key, $0) }
      }
  }
}

private struct BookCover: View {
  let title: String
  let image: CGImage?
  var width: CGFloat = 37
  var height: CGFloat = 47
  @Environment(\.colorScheme) var scheme
  @Environment(\.colorSchemeContrast) var contrast
  var body: some View {
    Group {
      if let image {
        Image(decorative: image, scale: 1)
          .resizable().aspectRatio(contentMode: .fit)
          .clipShape(RoundedRectangle(cornerRadius: 3))
      } else {
        placeholder
      }
    }
    .frame(width: width, height: height)
    .accessibilityHidden(true)
  }

  private var placeholder: some View {
    let palette = title.lowercased().utf8.reduce(0) { ($0 + Int($1)) % 3 }
    let light = [
      Color(red: 0.91, green: 0.86, blue: 0.74), Color(red: 0.80, green: 0.87, blue: 0.78),
      Color(red: 0.92, green: 0.80, blue: 0.73),
    ]
    let dark = [
      Color(red: 0.32, green: 0.29, blue: 0.23), Color(red: 0.21, green: 0.32, blue: 0.25),
      Color(red: 0.38, green: 0.26, blue: 0.21),
    ]
    let textColor: Color = scheme == .dark ? .white : Color(white: 0.18)
    return RoundedRectangle(cornerRadius: 3)
      .fill((scheme == .dark ? dark : light)[palette])
      .frame(width: width, height: height)
      .overlay(alignment: .leading) {
        Rectangle().fill(textColor.opacity(contrast == .increased ? 0.8 : 0.36)).frame(width: 4)
      }
      .overlay {
        Text(String(title.prefix(1)))
          .font(.title2.weight(.medium)).foregroundStyle(textColor)
      }
  }
}

struct BookRow: View {
  let book: Recording
  let sourceName: String
  let requests: CatalogCoverRequests
  var body: some View {
    HStack(alignment: .top, spacing: 12) {
      CoverArtwork(book: book, requests: requests) { image in
        BookCover(title: book.title, image: image)
      }
      VStack(alignment: .leading, spacing: 4) {
        Text(book.title).font(.headline).lineLimit(3)
        let credits = [book.readers?.joined(separator: ", "), book.duration].compactMap { $0 }
          .filter { !$0.isEmpty }.joined(separator: " · ")
        if !credits.isEmpty { Text(credits).font(.subheadline).lineLimit(2) }
        Text(
          book.origin == "site" || book.origin == nil
            ? sourceName : sourceName + " · " + book.provenance.lowercased()
        )
        .font(.subheadline).foregroundStyle(.secondary)
      }
      Spacer(minLength: 0)
    }
    .padding(.vertical, 6)
    .accessibilityElement(children: .combine)
  }
}

struct BookDetails: View {
  let book: Recording
  @ObservedObject var library: Library
  @Environment(\.self) private var environment
  var body: some View {
    ScrollView {
      VStack(alignment: .leading, spacing: 12) {
        CoverArtwork(book: book, requests: library.coverRequests) { image in
          if let image {
            ViewThatFits(in: .horizontal) {
              HStack(alignment: .top, spacing: 16) {
                heading.frame(
                  minWidth: 168, idealWidth: 168, maxWidth: .infinity, alignment: .leading)
                BookCover(title: book.title, image: image, width: 90, height: 100)
              }
              VStack(alignment: .leading, spacing: 12) {
                BookCover(title: book.title, image: image, width: 90, height: 100)
                heading
              }
            }
          } else {
            heading
          }
        }
        Grid(alignment: .leading, horizontalSpacing: 16, verticalSpacing: 8) {
          if let readers = book.readers, !readers.isEmpty {
            GridRow {
              Text("Читает").foregroundStyle(.secondary)
              Text(
                readers.enumerated().reduce(into: AttributedString()) { text, entry in
                  if entry.offset > 0 { text.append(AttributedString(", ")) }
                  var name = AttributedString(entry.element)
                  if (book.matched ?? []).contains(entry.element) { name.font = .body.bold() }
                  text.append(name)
                }
              ).textSelection(.enabled)
            }
          }
          if let duration = book.duration, !duration.isEmpty { info("Длительность", duration) }
          if let size = book.size {
            info("Размер", ByteCountFormatter.string(fromByteCount: size, countStyle: .file))
          }
          if book.source != "librivox" {
            GridRow {
              Text("Сиды").foregroundStyle(.secondary)
              TimelineView(.periodic(from: .now, by: 60)) { context in
                Text(book.seedSummary(at: context.date))
              }
            }
          }
          info("Сведения", book.provenance)
          if book.candidate == true { info("Язык", "Русский язык не подтверждён") }
        }.padding(.vertical, 8)
        let onShelf = library.onShelf(book.id)
        Button(
          onShelf ? "Убрать из избранного" : "Добавить в избранное",
          systemImage: onShelf ? "bookmark.fill" : "bookmark"
        ) {
          library.toggleShelf(book)
        }
        .disabled(!library.ready || !library.shelfLoaded || library.shelfBusy)
        .accessibilityIdentifier("shelf-toggle")
        let account = library.sessions[book.source]
        let rejected = library.rejectedSaveID == book.id
        if let name = book.filename, book.candidate != true {
          let signIn = rejected || (book.requiresLogin == true && account?.saved != true)
          if account?.action == "login" {
            HStack {
              ProgressView().controlSize(.small)
              Text("Открыто окно входа")
              Button("Отменить вход") { library.cancelLogin(book.source) }
            }
          } else {
            Button {
              if signIn { library.loginAndSave(book) } else { library.save(book) }
            } label: {
              Label(
                rejected
                  ? "Войти и повторить…"
                  : signIn
                    ? "Войти и сохранить .torrent…"
                    : name.lowercased().hasSuffix(".torrent")
                      ? "Сохранить .torrent…" : "Сохранить аудиокнигу…",
                systemImage: signIn ? "person.crop.circle" : "arrow.down.to.line")
            }
            .buttonStyle(.borderedProminent).tint(LibraryAccent().resolve(in: environment))
            .disabled(
              !library.ready || library.saving != nil || account?.request != nil
                || (signIn && library.changingAccount)
            )
            .accessibilityIdentifier(rejected ? "reconnect-save" : "save-recording")
          }
          if let message = account?.message {
            Text(message).font(.callout).textSelection(.enabled)
          }
          if book.torrentFilename != nil && !name.lowercased().hasSuffix(".torrent") {
            Button("Сохранить .torrent…") { library.save(book, torrent: true) }.disabled(
              !library.ready || library.saving != nil)
          }
        } else {
          Text("Прямое сохранение недоступно").font(.callout).foregroundStyle(.secondary)
        }
        if let link = book.browserPage {
          let tracker = BrowserTracker(rawValue: book.source) != nil
          Link(destination: link) {
            Label(
              tracker && book.candidate != true
                ? "Скачать через браузер…" : "Открыть на " + library.sourceName(book.source),
              systemImage: "arrow.up.right.square")
          }.accessibilityIdentifier("recording-browser")
          if tracker {
            Text(
              "Откроется страница этой раздачи. Войдите на сайт и скачайте файл в том же браузере."
            )
            .font(.caption).foregroundStyle(.secondary)
          }
        }
      }.frame(maxWidth: .infinity, alignment: .leading).padding(24)
    }
    .background(Color(nsColor: .textBackgroundColor))
    .task(id: library.ready ? book.id : nil) {
      if library.ready, book.requiresLogin == true, library.sessions[book.source] == nil {
        library.session(book.source, "status")
      }
    }
  }

  private var heading: some View {
    VStack(alignment: .leading, spacing: 8) {
      Text(library.sourceName(book.source)).font(.subheadline).foregroundStyle(.secondary)
      Text(book.title).font(.title.weight(.semibold))
        .fixedSize(horizontal: false, vertical: true).textSelection(.enabled)
        .accessibilityAddTraits(.isHeader)
      if let author = book.author, !author.isEmpty {
        Text(author).font(.title3).textSelection(.enabled)
      }
    }
  }

  private func info(_ label: String, _ value: String) -> some View {
    GridRow {
      Text(label).foregroundStyle(.secondary)
      Text(value).textSelection(.enabled)
    }
  }
}
