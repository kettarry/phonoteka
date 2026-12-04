import SwiftUI

struct FavoritesView: View {
  @ObservedObject var library: Library
  let grouping: ShelfGrouping
  @Binding var selectedGroup: String?
  let openDetails: () -> Void

  // An ensemble recording can appear under several readers in the same list.
  private struct Row: Hashable {
    let group: String
    let book: String
  }

  var body: some View {
    let groups = grouping.groups(library.shelf)
    List(selection: selection(in: groups)) {
      ForEach(groups, id: \.id) { group in
        Section(group.title) {
          ForEach(group.entries, id: \.id) { entry in
            let row = Row(group: group.id, book: entry.id)
            BookRow(
              book: entry.book, sourceName: library.sourceName(entry.book.source),
              requests: library.coverRequests
            )
            .contentShape(Rectangle()).tag(row)
            .accessibilityIdentifier("shelf-book-" + entry.id)
            .onTapGesture { activate(row) }
            .accessibilityAction { activate(row) }
          }
        }
      }
    }
    .listStyle(.inset)
    .accessibilityLabel("Избранное")
    .accessibilityIdentifier("shelf-list")
    .onKeyPress(.return) {
      guard library.shelfSelectedID != nil else { return .ignored }
      openDetails()
      return .handled
    }
  }

  private func selection(in groups: [ShelfGroup]) -> Binding<Row?> {
    Binding {
      guard let book = library.shelfSelectedID else { return nil }
      if let selectedGroup,
        groups.first(where: { $0.id == selectedGroup })?.entries.contains(where: { $0.id == book })
          == true
      {
        return Row(group: selectedGroup, book: book)
      }
      guard let group = groups.first(where: { $0.entries.contains { $0.id == book } }) else {
        return nil
      }
      return Row(group: group.id, book: book)
    } set: { row in
      selectedGroup = row?.group
      library.shelfSelectedID = row?.book
    }
  }

  private func activate(_ row: Row) {
    selectedGroup = row.group
    library.shelfSelectedID = row.book
    openDetails()
  }
}
