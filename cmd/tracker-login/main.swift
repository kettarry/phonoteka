import AppKit
import Darwin
import WebKit

// The parent reads stdout through an anonymous pipe. Only the tracker ID is
// passed on the command line. The WebKit data store lives for one login window.
private let loginURLs = [
    "rutracker": "https://rutracker.org/forum/login.php",
    "kinozal": "https://kinozal.me/login.php",
    "nnmclub": "https://nnmclub.to/forum/login.php",
]

enum LoginOrigin {
    case tracker, challenge, other
}

struct LoginFrame {
    let isMain: Bool
    let origin: LoginOrigin
}

struct LoginNavigation {
    let trackerHost: String

    func origin(of url: URL?) -> LoginOrigin {
        guard let url, url.scheme == "https", url.user == nil, url.password == nil,
              url.port == nil || url.port == 443 else { return .other }
        return classify(host: url.host)
    }

    private func classify(host: String?) -> LoginOrigin {
        switch host?.lowercased() {
        case trackerHost: return .tracker
        case "challenges.cloudflare.com" where trackerHost == "kinozal.me" || trackerHost == "rutracker.org":
            return .challenge
        default: return .other
        }
    }

    @MainActor func frame(_ info: WKFrameInfo) -> LoginFrame {
        let o = info.securityOrigin
        let secure = o.protocol == "https" && (o.port == 0 || o.port == 443)
        return LoginFrame(isMain: info.isMainFrame, origin: secure ? classify(host: o.host) : .other)
    }

    func allows(url: URL?, method: String?, source: LoginFrame, target: LoginFrame?, form: Bool) -> Bool {
        guard let target else { return false }
        let destination = origin(of: url)
        if destination == .tracker {
            if method == "GET" && !form {
                return !target.isMain || source.isMain || source.origin == .tracker
            }
            return source.origin == .tracker
        }
        guard destination == .challenge, !target.isMain else { return false }
        if method == "GET" && !form {
            return source.origin == .tracker || source.origin == .challenge
        }
        return (method == "POST" || method == "GET") && !source.isMain
            && source.origin == .challenge && target.origin == .challenge
    }

    static func challenged(_ response: URLResponse) -> Bool {
        (response as? HTTPURLResponse)?.value(forHTTPHeaderField: "cf-mitigated")?.lowercased() == "challenge"
    }
}

private struct SessionCookie: Encodable {
    let name: String
    let value: String
    let domain: String
    let path: String
    let expires: Int64?
    let secure: Bool

    init?(_ cookie: HTTPCookie, host: String) {
        let domain = cookie.domain.lowercased()
        guard domain == host || domain == "." + host,
              cookie.expiresDate.map({ $0 > Date() }) ?? true else { return nil }
        name = cookie.name
        value = cookie.value
        self.domain = host
        path = cookie.path
        secure = cookie.isSecure
        expires = cookie.expiresDate.map { Int64($0.timeIntervalSince1970) }
    }
}

@MainActor
private final class LoginWindow: NSObject, NSWindowDelegate, WKNavigationDelegate {
    let window: NSWindow
    let web: WKWebView
    let address: URL
    private static let instructions = "Войдите на сайте, затем нажмите «Сохранить вход»."
    let message = NSTextField(wrappingLabelWithString: LoginWindow.instructions)
    let policy: LoginNavigation
    private var challenge = false
    private var pageGeneration = 0
    let saveButton = NSButton(title: "Сохранить вход", target: nil, action: nil)

    init(address: URL) {
        self.address = address
        policy = LoginNavigation(trackerHost: address.host ?? "")
        let config = WKWebViewConfiguration()
        config.websiteDataStore = .nonPersistent()
        web = WKWebView(frame: .zero, configuration: config)
        window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 900, height: 680),
                          styleMask: [.titled, .closable, .resizable], backing: .buffered, defer: false)
        super.init()
        window.delegate = self
        web.navigationDelegate = self
        window.title = "Вход в Фонотеку · " + (address.host ?? "")
        window.minSize = NSSize(width: 520, height: 400)
        window.isReleasedWhenClosed = false
        let cancel = NSButton(title: "Отмена", target: self, action: #selector(cancelLogin))
        cancel.keyEquivalent = "\u{1b}"
        saveButton.target = self
        saveButton.action = #selector(save)
        saveButton.isEnabled = false
        let buttons = NSStackView()
        buttons.spacing = 12
        if policy.trackerHost == "kinozal.me" {
            let browser = NSButton(title: "Открыть Kinozal в браузере", target: self, action: #selector(openCatalog))
            browser.toolTip = "Открыть публичный каталог для ручного поиска"
            buttons.addArrangedSubview(browser)
        }
        buttons.addArrangedSubview(cancel)
        buttons.addArrangedSubview(saveButton)
        let bar = NSStackView(views: [message, buttons])
        bar.orientation = .vertical
        bar.alignment = .leading
        bar.spacing = 8
        bar.edgeInsets = NSEdgeInsets(top: 8, left: 12, bottom: 8, right: 12)
        let content = NSView()
        window.contentView = content
        for view in [web, bar] {
            view.translatesAutoresizingMaskIntoConstraints = false
            content.addSubview(view)
        }
        NSLayoutConstraint.activate([
            web.topAnchor.constraint(equalTo: content.topAnchor),
            web.leadingAnchor.constraint(equalTo: content.leadingAnchor),
            web.trailingAnchor.constraint(equalTo: content.trailingAnchor),
            web.bottomAnchor.constraint(equalTo: bar.topAnchor),
            bar.bottomAnchor.constraint(equalTo: content.bottomAnchor),
            bar.leadingAnchor.constraint(equalTo: content.leadingAnchor),
            bar.trailingAnchor.constraint(equalTo: content.trailingAnchor),
            message.widthAnchor.constraint(equalTo: bar.widthAnchor, constant: -24),
        ])
    }

    private var canSave: Bool {
        !challenge && !web.isLoading && policy.origin(of: web.url) == .tracker
    }

    @objc private func openCatalog() {
        guard policy.trackerHost == "kinozal.me",
              let catalog = URL(string: "https://kinozal.me/browse.php") else { return }
        if NSWorkspace.shared.open(catalog) { exit(3) }
        message.stringValue = "Не удалось открыть браузер по умолчанию. Можно продолжить вход здесь."
    }

    func open() {
        window.center()
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
        if policy.trackerHost == "kinozal.me" {
            DispatchQueue.main.asyncAfter(deadline: .now() + 30) { [weak self] in
                guard let self, self.message.stringValue == Self.instructions else { return }
                self.message.stringValue = "Если проверка затянулась, можно открыть каталог в браузере для ручного поиска. Для сохранения входа завершите его в этом окне."
            }
        }
        guard let host = address.host else { exit(1) }
        // Block insecure requests and sibling subdomains even for an HTTP cookie
        // originally set with Domain=.example. Cross-site HTTPS assets may be
        // required by the tracker's own login page and cannot receive that cookie.
        let escaped = host.replacingOccurrences(of: ".", with: "\\.")
        let rules: [[String: Any]] = [
            ["trigger": ["url-filter": "^wss?://"], "action": ["type": "block"]],
            ["trigger": ["url-filter": "^http://"], "action": ["type": "block"]],
            ["trigger": ["url-filter": "^https://[^/]*\\." + escaped + "[:/]"], "action": ["type": "block"]],
            ["trigger": ["url-filter": "^https://" + escaped + ":[0-9]+"], "action": ["type": "block"]],
            ["trigger": ["url-filter": "^https://" + escaped + ":443/"], "action": ["type": "ignore-previous-rules"]],
        ]
        guard let data = try? JSONSerialization.data(withJSONObject: rules),
              let json = String(data: data, encoding: .utf8) else { exit(1) }
        WKContentRuleListStore.default().compileContentRuleList(forIdentifier: "org.kettary.media-search." + host,
                                                                 encodedContentRuleList: json) { list, _ in
            guard let list else { exit(1) }
            self.web.configuration.userContentController.add(list)
            self.web.load(URLRequest(url: self.address))
        }
    }

    func webView(_ webView: WKWebView, decidePolicyFor navigationAction: WKNavigationAction,
                 decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        let form = navigationAction.navigationType == .formSubmitted || navigationAction.navigationType == .formResubmitted
        let allow = policy.allows(url: navigationAction.request.url, method: navigationAction.request.httpMethod,
                                  source: policy.frame(navigationAction.sourceFrame),
                                  target: navigationAction.targetFrame.map(policy.frame), form: form)
        decisionHandler(allow ? .allow : .cancel)
    }

    func webView(_ webView: WKWebView, didStartProvisionalNavigation navigation: WKNavigation!) {
        pageGeneration += 1
        saveButton.isEnabled = false
    }

    func webView(_ webView: WKWebView, decidePolicyFor navigationResponse: WKNavigationResponse,
                 decisionHandler: @escaping (WKNavigationResponsePolicy) -> Void) {
        let response = navigationResponse.response
        let origin = policy.origin(of: response.url)
        let allow = origin == .tracker || (!navigationResponse.isForMainFrame && origin == .challenge)
        if allow && navigationResponse.isForMainFrame {
            let wasChallenged = challenge
            challenge = LoginNavigation.challenged(response)
            if challenge {
                saveButton.isEnabled = false
                message.stringValue = "Cloudflare проверяет доступ к сайту. Завершите проверку в этом окне, чтобы продолжить вход."
            } else if wasChallenged {
                message.stringValue = Self.instructions
            }
        }
        decisionHandler(allow ? .allow : .cancel)
    }

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        saveButton.isEnabled = canSave
    }

    func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!,
                 withError error: Error) {
        guard (error as NSError).code != NSURLErrorCancelled, !challenge else { return }
        message.stringValue = "Не удалось открыть сайт. Проверьте подключение и повторите вход."
    }

    @objc private func save() {
        guard canSave else { return }
        let generation = pageGeneration
        saveButton.isEnabled = false
        // A guest or verification page can also set cookies. Check the site's
        // signed-in navigation before offering those cookies to the application.
        web.evaluateJavaScript("""
            Array.from(document.links).some(link => {
                const url = new URL(link.href, location.href);
                return url.origin === location.origin && (
                    /(?:^|\\/)logout(?:\\.php)?$/.test(url.pathname) ||
                    url.searchParams.has('logout') || url.searchParams.get('mode') === 'logout' ||
                    /^(выход|выйти)(?:\\s|$)/i.test(link.textContent.trim())
                );
            })
            """) { result, _ in
            guard self.pageGeneration == generation, self.canSave else { return }
            guard result as? Bool == true else {
                self.message.stringValue = "Сайт ещё не подтвердил вход. Войдите в аккаунт и попробуйте снова."
                self.saveButton.isEnabled = true
                return
            }
            self.web.configuration.websiteDataStore.httpCookieStore.getAllCookies { cookies in
                guard self.pageGeneration == generation, self.canSave else { return }
                guard let host = self.address.host else { exit(1) }
                let session = cookies.compactMap { SessionCookie($0, host: host) }
                guard !session.isEmpty, let data = try? JSONEncoder().encode(session),
                      data.count <= 256 * 1024 else {
                    self.message.stringValue = "Не удалось получить сессию сайта. Повторите вход."
                    self.saveButton.isEnabled = true
                    return
                }
                FileHandle.standardOutput.write(data)
                exit(0)
            }
        }
    }

    @objc private func cancelLogin() { window.close() }
    func windowWillClose(_ notification: Notification) { exit(2) }
}

#if LOGIN_POLICY_TESTS
runLoginPolicyTests()
#else
var output = stat()
guard fstat(STDOUT_FILENO, &output) == 0, (output.st_mode & S_IFMT) == S_IFIFO,
      CommandLine.arguments.count == 2,
      let raw = loginURLs[CommandLine.arguments[1]], let url = URL(string: raw) else { exit(1) }

MainActor.assumeIsolated {
    let app = NSApplication.shared
    app.setActivationPolicy(.regular)
    let menu = NSMenu()
    let edit = NSMenu(title: "Правка")
    let editItem = NSMenuItem(title: "Правка", action: nil, keyEquivalent: "")
    menu.addItem(editItem)
    editItem.submenu = edit
    for (title, action, key) in [("Копировать", "copy:", "c"), ("Вставить", "paste:", "v"),
                                 ("Вырезать", "cut:", "x"), ("Выбрать всё", "selectAll:", "a")] {
        edit.addItem(withTitle: title, action: Selector(action), keyEquivalent: key)
    }
    app.mainMenu = menu
    let controller = LoginWindow(address: url)
    controller.open()
    withExtendedLifetime(controller) { app.run() }
}
#endif
