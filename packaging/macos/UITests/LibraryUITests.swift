import AppKit
import XCTest

final class LibraryUITests: XCTestCase {
  @MainActor
  func testFavoriteSurvivesRelaunchAndCanBeRemoved() throws {
    let profile = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    let app = XCUIApplication()
    app.launchArguments = ["--fixture", "--profile", profile.path]
    defer {
      app.terminate()
      try? FileManager.default.removeItem(at: profile)
    }

    app.launch()
    let query = app.textFields["search-query"]
    XCTAssertTrue(query.waitForExistence(timeout: 10))
    query.click()
    query.typeText("Отрочество")
    app.buttons["search-submit"].click()
    let favorite = app.buttons["shelf-toggle"]
    XCTAssertTrue(favorite.waitForExistence(timeout: 10))
    favorite.click()
    let removedLabel = NSPredicate(format: "label == %@", "Убрать из избранного")
    let added = XCTNSPredicateExpectation(predicate: removedLabel, object: favorite)
    XCTAssertEqual(XCTWaiter.wait(for: [added], timeout: 5), .completed)
    app.terminate()
    app.launch()
    let favoritesSection = app.radioButtons["Избранное"]
    XCTAssertTrue(favoritesSection.waitForExistence(timeout: 10))
    favoritesSection.click()
    XCTAssertTrue(app.staticTexts["Отрочество"].firstMatch.waitForExistence(timeout: 10))
    for label in ["По чтецу", "По автору", "По дате добавления"] {
      app.radioButtons[label].click()
      XCTAssertTrue(favorite.exists)
    }
    favorite.click()
    XCTAssertTrue(app.staticTexts["В избранном пока нет книг"].waitForExistence(timeout: 10))
  }

  @MainActor
  func testReaderSearchAndSave() throws {
    let app = XCUIApplication()
    app.launchArguments = ["--fixture"]
    app.launch()
    defer { app.terminate() }
    let addReader = app.buttons["add-reader"]
    XCTAssertTrue(addReader.waitForExistence(timeout: 10))
    addReader.click()
    let readers = app.textFields["reader-input"]
    XCTAssertTrue(readers.waitForExistence(timeout: 10))
    readers.click()
    readers.typeText("Иван Иванов")
    app.buttons["search-submit"].click()
    let save = app.buttons["save-recording"]
    XCTAssertTrue(save.waitForExistence(timeout: 10))
    save.click()
    let nameField = app.textFields["saveAsNameTextField"]
    XCTAssertTrue(nameField.waitForExistence(timeout: 5))
    app.typeKey(.escape, modifierFlags: [])
    XCTAssertTrue(save.waitForExistence(timeout: 5))

    save.click()
    let data = try saveSelectedFile(in: app)
    XCTAssertEqual(data.prefix(4), Data([0x50, 0x4b, 0x03, 0x04]))
  }

  @MainActor
  func testSignInAndSaveRuTrackerCatalogTorrent() throws {
    let app = XCUIApplication()
    app.launchArguments = ["--fixture"]
    app.launch()
    defer { app.terminate() }
    let query = app.textFields["search-query"]
    XCTAssertTrue(query.waitForExistence(timeout: 10))
    query.click()
    query.typeText("Отрочество")
    app.buttons["search-submit"].click()
    let save = app.buttons["save-recording"]
    XCTAssertTrue(save.waitForExistence(timeout: 5))
    save.click()
    XCTAssertTrue(app.textFields["saveAsNameTextField"].waitForExistence(timeout: 5))
    app.typeKey(.escape, modifierFlags: [])
    XCTAssertTrue(save.waitForExistence(timeout: 5))
    XCTAssertEqual(save.label, "Сохранить .torrent…")
    save.click()
    let data = try saveSelectedFile(in: app)
    XCTAssertTrue(data.starts(with: Data("d4:info".utf8)))
    XCTAssertTrue(app.buttons["Показать в Finder"].waitForExistence(timeout: 5))
  }

  @MainActor
  private func saveSelectedFile(in app: XCUIApplication) throws -> Data {
    let folder = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: false)
    defer { try? FileManager.default.removeItem(at: folder) }
    let nameField = app.textFields["saveAsNameTextField"]
    XCTAssertTrue(nameField.waitForExistence(timeout: 5))
    let fileName = try XCTUnwrap(nameField.value as? String)
    app.typeKey("g", modifierFlags: [.command, .shift])
    let directory = app.textFields["PathTextField"]
    XCTAssertTrue(directory.waitForExistence(timeout: 5))
    directory.typeKey("a", modifierFlags: .command)
    directory.typeText(folder.path)
    app.typeKey(.return, modifierFlags: [])
    let confirm = app.buttons["OKButton"]
    XCTAssertTrue(confirm.waitForExistence(timeout: 5))
    confirm.click()
    let fileURL = folder.appendingPathComponent(fileName)
    let saved = XCTNSPredicateExpectation(
      predicate: NSPredicate { _, _ in
        FileManager.default.fileExists(atPath: fileURL.path)
      }, object: nil)
    XCTAssertEqual(XCTWaiter.wait(for: [saved], timeout: 10), .completed)
    return try Data(contentsOf: fileURL)
  }

  @MainActor
  func testSearchAppearance() {
    for appearance in ["Light", "Dark"] {
      let app = XCUIApplication()
      app.launchArguments = ["--fixture", "-AppleInterfaceStyle", appearance]
      app.launch()
      let query = app.textFields["search-query"]
      XCTAssertTrue(query.waitForExistence(timeout: 10))
      query.click()
      query.typeText("Детство")
      app.buttons["search-submit"].click()
      XCTAssertTrue(app.buttons["save-recording"].waitForExistence(timeout: 10))
      let screenshot = XCTAttachment(screenshot: app.windows.firstMatch.screenshot())
      screenshot.name = "Поиск · " + appearance
      screenshot.lifetime = .keepAlways
      add(screenshot)
      app.terminate()
    }
  }

  @MainActor
  func testSettingsKeyboardShortcut() {
    let app = XCUIApplication()
    app.launchArguments = ["--fixture"]
    app.launch()
    defer { app.terminate() }
    app.typeKey(",", modifierFlags: .command)
    let source = app.descendants(matching: .any)["source-rutor"]
    XCTAssertTrue(source.waitForExistence(timeout: 10))
  }
}
