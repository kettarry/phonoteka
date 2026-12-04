import AppKit
import SwiftUI

struct SettingsWindow: View {
  @ObservedObject var library: Library
  @ObservedObject var updates: ApplicationUpdates

  var body: some View {
    ScrollView {
      VStack(alignment: .leading, spacing: 16) {
        if updates.isConfigured {
          Toggle("Автоматически проверять обновления Фонотеки", isOn: Binding(
            get: { updates.automaticallyChecks }, set: updates.setAutomaticChecks))
          Divider()
        }
        Text("Источники поиска").font(.title2.bold())
        if let message = library.settingsError ?? library.connectionError {
          Text(message).foregroundStyle(.primary)
          if library.connectionError != nil { Button("Переподключиться") { library.connect() } }
        }
        ForEach(library.sources) { source in
          VStack(alignment: .leading, spacing: 8) {
            Toggle(
              isOn: Binding(
                get: { source.enabled }, set: { library.toggleSource(source.id, enabled: $0) })
            ) {
              Text(source.name).font(.headline)
            }
            .toggleStyle(.switch)
            .disabled(!library.ready || library.settingsRequest != nil)
            .accessibilityLabel("Искать в " + source.name)
            .accessibilityIdentifier("source-" + source.id)
            if source.account { account(source) }
          }
          Divider()
        }
      }.padding(24)
    }
    .frame(width: 470, height: 480)
    .onAppear { library.inspectSessions() }
    .onChange(of: library.ready) { _, ready in if ready { library.inspectSessions() } }
    .onExitCommand { NSApp.keyWindow?.close() }
  }

  @ViewBuilder private func account(_ source: SourceOption) -> some View {
    let session = library.sessions[source.id]
    let status: String =
      switch session?.action {
      case "status": "Проверяем вход…"
      case "login": "Открыто окно входа"
      case "logout": "Выход…"
      default:
        session?.saved.map { $0 ? "Аккаунт подключён" : "Аккаунт не подключён" }
          ?? "Состояние входа неизвестно"
      }
    Text("Сессия Фонотеки · " + status).font(.callout).foregroundStyle(.secondary)
    if let message = session?.message { Text(message).font(.callout).textSelection(.enabled) }
    HStack {
      if session?.action == "login" {
        Button("Отменить вход") { library.cancelLogin(source.id) }
      } else {
        Button(session?.saved == true ? "Переподключить…" : "Подключить…") {
          library.session(source.id, "login")
        }
        if session?.saved == true { Button("Выйти") { library.session(source.id, "logout") } }
        if session?.message != nil { Button("Проверить") { library.session(source.id, "status") } }
      }
      Spacer()
      if let link = source.loginPage.flatMap(URL.init(string:)), link.scheme == "https" {
        Link("Войти в браузере ↗", destination: link)
          .accessibilityLabel("Открыть вход на " + source.name + " в браузере")
      }
    }
    .disabled(
      !library.ready
        || (session?.action != "login" && (session?.request != nil || library.changingAccount)))
  }
}
