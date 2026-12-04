import AppKit
import SwiftUI

private final class WindowNavigation: ObservableObject {
  @Published var editingReader = false
  @Published var showSources = false
  @Published var compactDetail = false
  @Published var selectedShelfGroup: String?
}

struct SearchWindow: View {
  static let windowTitle: String = {
    let name = Bundle.main.object(forInfoDictionaryKey: "CFBundleDisplayName") as? String ?? "Фонотека"
    guard let version = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String,
          !version.isEmpty else { return name }
    return "\(name) \(version)"
  }()

  @ObservedObject var library: Library
  @FocusState private var focus: SearchField?
  @Environment(\.openSettings) private var openSettings
  @StateObject private var navigation = WindowNavigation()
  @AppStorage("favorites.grouping") private var grouping = ShelfGrouping.date

  var body: some View {
    VStack(spacing: 0) {
      if library.showingShelf {
        HStack {
          Picker("Группировать", selection: $grouping) {
            ForEach(ShelfGrouping.allCases) { group in Text(group.title).tag(group) }
          }
          .pickerStyle(.segmented).fixedSize().accessibilityIdentifier("shelf-grouping")
          Spacer(minLength: 0)
        }
        .padding(.horizontal, 18).padding(.vertical, 12)
        .background(Color(nsColor: .controlBackgroundColor))
      } else {
        searchBar
      }
      Divider()
      GeometryReader { frame in
        if library.showingShelf && library.shelf.isEmpty {
          emptyShelf.frame(maxWidth: .infinity, maxHeight: .infinity)
        } else if !library.showingShelf && library.search.rows.isEmpty {
          emptyResults.frame(maxWidth: .infinity, maxHeight: .infinity)
        } else if frame.size.width >= 760 {
          HSplitView {
            recordingsList(compact: false).frame(minWidth: 275, idealWidth: frame.size.width * 0.52)
            if let selected = library.visibleSelection {
              BookDetails(book: selected, library: library).frame(minWidth: 270)
            } else {
              Text("Выберите исполнение").frame(maxWidth: .infinity, maxHeight: .infinity)
            }
          }
        } else {
          ZStack(alignment: .topLeading) {
            recordingsList(compact: true).opacity(
              navigation.compactDetail && library.visibleSelection != nil ? 0 : 1
            )
            .accessibilityHidden(navigation.compactDetail && library.visibleSelection != nil)
            .allowsHitTesting(!navigation.compactDetail || library.visibleSelection == nil)
            .disabled(navigation.compactDetail && library.visibleSelection != nil)
            if navigation.compactDetail, let selected = library.visibleSelection {
              VStack(alignment: .leading, spacing: 0) {
                Button("Назад", systemImage: "chevron.left") { navigation.compactDetail = false }
                  .keyboardShortcut(.escape, modifiers: []).padding(.leading, 16).padding(.top, 10)
                BookDetails(book: selected, library: library)
              }.background(Color(nsColor: .textBackgroundColor))
            }
          }
        }
      }
      Divider()
      footer
    }
    .frame(minWidth: 500, minHeight: 420)
    .toolbar {
      ToolbarItem(placement: .principal) {
        Picker("Раздел", selection: $library.showingShelf) {
          Text("Поиск").tag(false)
          Text("Избранное").tag(true)
        }
        .pickerStyle(.segmented).labelsHidden().accessibilityIdentifier("library-sections")
      }
      ToolbarItem(placement: .primaryAction) {
        Button("Источники…", systemImage: "slider.horizontal.3") { openSettings() }
          .labelStyle(.titleAndIcon).accessibilityIdentifier("open-settings")
      }
    }
    .onAppear { if !library.showingShelf { focus = .query } }
    .onChange(of: library.showingShelf) { _, showingShelf in
      navigation.compactDetail = false
      navigation.showSources = false
      if showingShelf {
        focus = nil
      } else {
        focus = .query
      }
    }
    .onReceive(NotificationCenter.default.publisher(for: .focusSearch)) { _ in
      NSApp.activate(ignoringOtherApps: true)
      library.showingShelf = false
      focus = .query
    }
    .onChange(of: library.search.answeredCount) { _, count in
      guard count > 0, !library.showingShelf else { return }
      NSAccessibility.post(
        element: NSApp as Any, notification: .announcementRequested,
        userInfo: [.announcement: summary, .priority: NSAccessibilityPriorityLevel.low.rawValue])
    }
  }

  private var searchBar: some View {
    VStack(alignment: .leading, spacing: 10) {
      HStack(spacing: 10) {
        HStack {
          Image(systemName: "magnifyingglass").foregroundStyle(.secondary).accessibilityHidden(true)
          TextField("Название или автор", text: $library.draft.query)
            .textFieldStyle(.plain)
            .focused($focus, equals: .query)
            .accessibilityIdentifier("search-query")
            .onSubmit { find() }
            .onChange(of: library.draft.query) { _, _ in
              if library.inputError?.field == .query { library.inputError = nil }
            }
        }
        .padding(.horizontal, 9).padding(.vertical, 6)
        .background(Color(nsColor: .textBackgroundColor), in: RoundedRectangle(cornerRadius: 6))
        .overlay {
          RoundedRectangle(cornerRadius: 6).strokeBorder(
            border(.query), lineWidth: focus == .query ? 2 : 1)
        }
        Button("Найти") { find() }.disabled(!library.ready).accessibilityIdentifier("search-submit")
        if library.search.isRunning { Button("Остановить") { library.stopSearch() } }
      }
      HStack(spacing: 8) {
        Text("Чтецы").foregroundStyle(.secondary)
        if !library.draft.readers.isEmpty {
          ScrollViewReader { reader in
            ScrollView(.horizontal) {
              HStack(spacing: 5) {
                ForEach(library.draft.readers, id: \.self) { name in
                  Button {
                    library.draft.readers.removeAll { $0 == name }
                    library.inputError = nil
                  } label: {
                    HStack(spacing: 4) {
                      Text(name).lineLimit(1)
                      Image(systemName: "xmark").font(.caption2)
                    }
                    .padding(.horizontal, 7).padding(.vertical, 3).background(
                      .quaternary, in: RoundedRectangle(cornerRadius: 4))
                  }.buttonStyle(.plain).accessibilityLabel("Удалить чтеца " + name).id(name)
                }
              }
            }
            .scrollIndicators(.automatic)
            .onChange(of: library.draft.readers.count) { _, _ in
              if let last = library.draft.readers.last { reader.scrollTo(last, anchor: .trailing) }
            }
          }
        }
        if navigation.editingReader {
          TextField("Имя чтеца", text: $library.draft.pendingReader)
            .frame(minWidth: 94, idealWidth: 145, maxWidth: 190)
            .focused($focus, equals: .reader).accessibilityIdentifier("reader-input")
            .overlay {
              if library.inputError?.field == .reader {
                RoundedRectangle(cornerRadius: 4).stroke(.red, lineWidth: 2)
              }
            }
            .onChange(of: library.draft.pendingReader) { _, _ in
              if library.inputError?.field == .reader { library.inputError = nil }
            }
            .onSubmit { library.addReader() }
            .onExitCommand {
              navigation.editingReader = false
              focus = .query
            }
        } else {
          Button(library.draft.pendingReader.isEmpty ? "Добавить…" : library.draft.pendingReader) {
            navigation.editingReader = true
          }
          .lineLimit(1).accessibilityIdentifier("add-reader")
        }
        if library.draft.readers.count > 1 {
          Picker("Совпадение чтецов", selection: $library.draft.mode) {
            Text("Все вместе").tag("all")
            Text("Любой").tag("any")
          }.pickerStyle(.segmented).fixedSize().labelsHidden()
        }
        Spacer(minLength: 0)
      }
      if let error = library.inputError {
        Label(error.message, systemImage: "exclamationmark.circle").font(.callout)
      }
    }
    .padding(.horizontal, 18).padding(.vertical, 12)
    .background(Color(nsColor: .controlBackgroundColor))
    .onChange(of: navigation.editingReader) { _, value in if value { focus = .reader } }
  }

  private func border(_ field: SearchField) -> Color {
    if library.inputError?.field == field { return .red }
    return focus == field ? .accentColor : Color(nsColor: .separatorColor)
  }

  private func find() {
    library.find()
    if let error = library.inputError {
      if error.field == .reader { navigation.editingReader = true }
      focus = error.field
    } else {
      navigation.compactDetail = false
      navigation.editingReader = false
    }
  }

  @ViewBuilder private var emptyResults: some View {
    if library.ready && library.enabledIDs.isEmpty {
      VStack(spacing: 10) {
        Text("Включите источник для поиска")
        Button("Источники…") { openSettings() }
      }
    } else if library.search.terms == nil {
      Text("Ищите по названию, автору или чтецу").foregroundStyle(.secondary)
    } else if library.search.isRunning {
      ProgressView("Идёт поиск…").controlSize(.small)
    } else if library.search.stopped {
      Text("Поиск остановлен").foregroundStyle(.secondary)
    } else if library.search.failedCount > 0 {
      Button("Поиск неполный · Состояние источников") { navigation.showSources = true }
    } else {
      Text("Совпадений нет. Измените название или уберите чтеца.").foregroundStyle(.secondary)
    }
  }

  @ViewBuilder private var emptyShelf: some View {
    if library.shelfLoaded {
      ContentUnavailableView {
        Label("В избранном пока нет книг", systemImage: "bookmark")
      } description: {
        Text("В карточке найденной аудиокниги нажмите «Добавить в избранное».")
      } actions: {
        Button("Перейти к поиску") { library.showingShelf = false }
      }
    } else if library.shelfBusy {
      ProgressView("Загрузка избранного…").controlSize(.small)
    }
  }

  @ViewBuilder private func recordingsList(compact: Bool) -> some View {
    if library.showingShelf {
      FavoritesView(
        library: library, grouping: grouping, selectedGroup: $navigation.selectedShelfGroup
      ) {
        if compact { navigation.compactDetail = true }
      }
    } else {
      resultList(compact: compact)
    }
  }

  private func resultList(compact: Bool) -> some View {
    List(selection: $library.search.selectedID) {
      if !library.search.confirmed.isEmpty {
        Section("Русская озвучка · \(library.search.confirmed.count)") {
          rows(library.search.confirmed, compact: compact)
        }
      }
      if !library.search.candidates.isEmpty {
        Button {
          library.search.showCandidates.toggle()
          if !library.search.showCandidates && library.search.selected?.candidate == true {
            library.search.selectedID = library.search.confirmed.first?.id
          }
        } label: {
          Label(
            "Язык озвучки не указан · \(library.search.candidates.count)",
            systemImage: library.search.showCandidates ? "chevron.down" : "chevron.right"
          ).font(.headline)
        }.buttonStyle(.plain)
          .accessibilityValue(library.search.showCandidates ? "Раскрыто" : "Свёрнуто")
        if library.search.showCandidates { rows(library.search.candidates, compact: compact) }
      }
    }.listStyle(.inset)
      .accessibilityLabel("Исполнения")
      .accessibilityIdentifier("search-results")
      .onKeyPress(.return) {
        guard compact, library.search.selected != nil else { return .ignored }
        navigation.compactDetail = true
        return .handled
      }
  }

  @ViewBuilder private func rows(_ items: [Recording], compact: Bool) -> some View {
    ForEach(items) { book in
      BookRow(
        book: book, sourceName: library.sourceName(book.source), requests: library.coverRequests
      )
      .contentShape(Rectangle()).tag(book.id)
      .accessibilityIdentifier("recording-" + book.source + "-" + book.id)
      .onTapGesture {
        library.search.selectedID = book.id
        if compact { navigation.compactDetail = true }
      }
      .accessibilityAction {
        library.search.selectedID = book.id
        if compact { navigation.compactDetail = true }
      }
    }
  }

  private var summary: String {
    if library.search.terms == nil { return "" }
    let count =
      "Ответили \(library.search.answeredCount) из \(library.search.order.count) источников"
    if library.search.isRunning { return count }
    if library.search.stopped { return "Поиск остановлен · " + count }
    if library.search.failedCount > 0 { return "Поиск неполный · " + count }
    return count
  }

  private var footer: some View {
    VStack(alignment: .leading, spacing: 8) {
      if let error = library.connectionError {
        HStack {
          Text(error)
          Button("Восстановить поиск") { library.connect(recover: true) }
        }
      } else if !library.ready {
        HStack {
          ProgressView().controlSize(.small)
          Text("Открывается библиотека…")
        }
      } else if !library.showingShelf && library.search.terms != nil {
        HStack {
          if library.search.isRunning { ProgressView().controlSize(.small) }
          Button {
            navigation.showSources.toggle()
          } label: {
            Label(summary, systemImage: "chevron.up")
          }.popover(isPresented: $navigation.showSources, arrowEdge: .top) { sourceProgress }
          if library.changedSources { Button("Повторить поиск") { library.repeatSearch() } }
        }
      }
      if let error = library.shelfError {
        HStack {
          Text(error)
          Button("Обновить избранное") { library.loadShelf() }
            .disabled(!library.ready || library.shelfBusy)
        }
      }
      if !library.saveStatus.isEmpty { downloadStatus }
    }
    .font(.callout).frame(maxWidth: .infinity, alignment: .leading)
    .padding(.horizontal, 16).padding(.vertical, 8)
  }

  private var sourceProgress: some View {
    ScrollView {
      VStack(alignment: .leading, spacing: 12) {
        ForEach(library.search.order, id: \.self) { source in
          if let response = library.search.responses[source] {
            HStack {
              Text(library.sourceName(source)).font(.headline)
              Spacer()
              switch response.phase {
              case .waiting, .running:
                ProgressView().controlSize(.small).accessibilityLabel("Идёт поиск")
              case .complete: Text("Ответил").foregroundStyle(.secondary)
              case .failed, .stopped:
                Button("Повторить") { library.retry(source: source) }.disabled(
                  !library.enabledIDs.contains(source))
              }
            }
            ForEach(Array(response.notes.enumerated()), id: \.offset) { _, note in
              Text(note).font(.callout).textSelection(.enabled)
            }
            if let tracker = BrowserTracker(rawValue: source) {
              Link(
                "Искать на " + library.sourceName(source) + " в браузере ↗",
                destination: tracker.searchPage
              )
              .accessibilityIdentifier("browser-search-" + source)
            }
            Divider()
          }
        }
        Button("Источники…") {
          navigation.showSources = false
          openSettings()
        }
      }.padding(16)
    }.frame(width: 330, height: 280)
  }

  private var downloadStatus: some View {
    VStack(alignment: .leading, spacing: 5) {
      HStack {
        Text(library.saveStatus).lineLimit(2)
        if library.saving != nil {
          Spacer()
          Button("Отменить сохранение") { library.cancelSave() }
        } else if let url = library.saved {
          Button("Показать в Finder") { NSWorkspace.shared.activateFileViewerSelecting([url]) }
          if library.savedTorrent { Button("Открыть в клиенте") { library.openSavedTorrent() } }
        } else if library.saveFailed && library.ready {
          if library.canChooseAnotherFolder {
            Button("Выбрать другую папку…") { library.chooseAnotherFolder() }
          }
          if !library.showingShelf && library.search.terms != nil {
            Button("Повторить поиск") { library.repeatSearch() }
          }
        }
      }
      if library.saving != nil {
        if let total = library.total, total > 0 {
          ProgressView(value: Double(min(library.bytes, total)), total: Double(total))
            .progressViewStyle(.linear)
        } else {
          ProgressView().progressViewStyle(.linear)
        }
        if library.bytes > 0 {
          Text(ByteCountFormatter.string(fromByteCount: library.bytes, countStyle: .file)).font(
            .caption)
        }
      }
    }
  }
}
