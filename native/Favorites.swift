import Foundation

struct ShelfEntry: Identifiable {
  let book: Recording
  let addedAt: Date
  var id: String { book.id }

  init?(_ book: Recording) {
    guard !book.source.isEmpty, let seconds = book.addedAt, seconds.isFinite else { return nil }
    self.book = book
    addedAt = Date(timeIntervalSince1970: seconds)
  }
}

struct ShelfGroup: Identifiable {
  let id: String
  let title: String
  let entries: [ShelfEntry]
}

enum ShelfGrouping: String, CaseIterable, Identifiable {
  case date, reader, author
  var id: Self { self }

  var title: String {
    switch self {
    case .date: "По дате добавления"
    case .reader: "По чтецу"
    case .author: "По автору"
    }
  }

  func groups(_ entries: [ShelfEntry], calendar: Calendar = .current) -> [ShelfGroup] {
    let newest = entries.sorted { lhs, rhs in
      lhs.addedAt == rhs.addedAt ? lhs.id < rhs.id : lhs.addedAt > rhs.addedAt
    }
    let locale = Locale(identifier: "ru_RU")
    if self == .date {
      let byDay = Dictionary(grouping: newest) { calendar.startOfDay(for: $0.addedAt) }
      let format = Date.FormatStyle(
        date: .long, time: .omitted, locale: locale,
        calendar: calendar, timeZone: calendar.timeZone)
      return byDay.keys.sorted(by: >).map { day in
        ShelfGroup(
          id: String(day.timeIntervalSince1970), title: day.formatted(format),
          entries: byDay[day] ?? [])
      }
    }

    var labels: [String: String] = [:]
    var byName: [String: [ShelfEntry]] = [:]
    for entry in newest {
      let credits: [String]
      if self == .reader {
        credits = entry.book.readers ?? []
      } else if let authors = entry.book.authors,
        authors.contains(where: {
          !$0.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
        })
      {
        credits = authors
      } else {
        credits = [entry.book.author ?? ""]
      }
      var keys = Set<String>()
      for raw in credits {
        let name = raw.split(whereSeparator: { $0.isWhitespace }).joined(separator: " ")
        guard !name.isEmpty else { continue }
        let key = name.lowercased(with: locale)
        if keys.insert(key).inserted {
          labels[key] = labels[key] ?? name
          byName[key, default: []].append(entry)
        }
      }
      if keys.isEmpty { byName["", default: []].append(entry) }
    }
    let ordered = byName.keys.sorted { a, b in
      if a.isEmpty || b.isEmpty { return !a.isEmpty && b.isEmpty }
      return a.compare(b, options: [.numeric], locale: locale) == .orderedAscending
    }
    return ordered.map { key in
      ShelfGroup(
        id: key, title: labels[key] ?? (self == .reader ? "Чтец не указан" : "Автор не указан"),
        entries: byName[key] ?? [])
    }
  }
}
