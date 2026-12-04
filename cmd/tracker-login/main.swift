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
        case "challenges.cloudflare.com" where loginURLs.values.contains(where: { URL(string: $0)?.host == trackerHost }):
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

    // Keep this check in WebKit's isolated world. Only a boolean leaves it.
    static let signedInPage = #"""
        (() => {
            if (Array.from(document.querySelectorAll('input[type="password"]'))
                .some(field => field.getClientRects().length > 0)) return false;
            const content = 'article, blockquote, .postbody, .post_body, .comment, .signature';
            const username = document.getElementById('logged-in-username');
            if (location.hostname === 'rutracker.org' && username && !username.closest(content)
                && username.textContent.trim() && username.getClientRects().length > 0) return true;
            const logout = (path, query) => {
                const route = path.split('/').pop().toLowerCase();
                if (route === 'logout.php' || route === 'logout') return true;
                if (route !== 'login.php' && route !== 'ucp.php' && route !== 'index.php') return false;
                return /(?:^[?]|&)(?:logout=(?:true|1|yes)|mode=logout)(?:&|$)/i.test(query);
            };
            return Array.from(document.links).some(link =>
                link.origin === location.origin && !link.closest(content) && logout(link.pathname, link.search)
            ) || Array.from(document.forms).some(form => {
                if (form.closest(content)) return false;
                const route = new URL(form.action, location.href);
                if (route.origin !== location.origin) return false;
                for (const field of form.querySelectorAll('input[type="hidden"]')) {
                    if (field.name === 'logout' || field.name === 'mode')
                        route.searchParams.set(field.name, field.value);
                }
                return logout(route.pathname, route.search);
            });
        })()
        """#

    static func challenged(_ response: URLResponse) -> Bool {
        (response as? HTTPURLResponse)?.value(forHTTPHeaderField: "cf-mitigated")?.lowercased() == "challenge"
    }
}

struct SessionCookie: Encodable {
    let name: String
    let value: String
    let domain: String
    let path: String
    let expires: Int64?
    let secure: Bool

    init?(_ cookie: HTTPCookie, host: String) {
        let domain = cookie.domain.lowercased()
        let key = cookie.name.lowercased()
        // Site verification and analytics cookies do not represent an account.
        guard !["cf_clearance", "__cf_bm", "_cfuvid", "_ga", "_gid"].contains(key),
              !["cf_chl_", "_ga_", "_ym_"].contains(where: key.hasPrefix),
              !cookie.name.isEmpty, !cookie.value.isEmpty, cookie.path.hasPrefix("/"),
              domain == host || domain == "." + host,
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
    private static let instructions = "Войдите в аккаунт трекера в этом окне, затем сохраните вход для Фонотеки."
    let message = NSTextField(wrappingLabelWithString: LoginWindow.instructions)
    let policy: LoginNavigation
    private var challenge = false
    private var pageGeneration = 0
    private var checking = false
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
        let browser = NSButton(title: "Продолжить в браузере", target: self, action: #selector(openBrowser))
        browser.toolTip = "Войти на сайте и скачать файл в той же сессии браузера"
        browser.setAccessibilityIdentifier("continue-in-browser")
        buttons.addArrangedSubview(browser)
        buttons.addArrangedSubview(cancel)
        buttons.addArrangedSubview(saveButton)
        let hint = NSTextField(wrappingLabelWithString: "Если проверка повторяется, продолжите в обычном браузере. Вход и скачивание останутся в браузере.")
        hint.textColor = .secondaryLabelColor
        hint.font = .systemFont(ofSize: NSFont.smallSystemFontSize)
        let bar = NSStackView(views: [message, hint, buttons])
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
            hint.widthAnchor.constraint(equalTo: bar.widthAnchor, constant: -24),
            message.widthAnchor.constraint(equalTo: bar.widthAnchor, constant: -24),
        ])
    }

    private var canSave: Bool {
        !challenge && !web.isLoading && policy.origin(of: web.url) == .tracker
    }

    @objc private func openBrowser() {
        // The native client knows which release initiated login and opens that page.
        if ProcessInfo.processInfo.environment["PHONOTEKA_BROWSER_HANDOFF"] == "1" { exit(4) }
        let search = policy.trackerHost == "kinozal.me" ? "/browse.php" : "/forum/tracker.php"
        if let page = URL(string: search, relativeTo: address)?.absoluteURL, NSWorkspace.shared.open(page) { exit(3) }
        message.stringValue = "Не удалось открыть браузер по умолчанию. Можно продолжить вход здесь."
    }

    func open() {
        window.center()
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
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
        checking = false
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
        checkAccount(saveIfConfirmed: false)
    }

    func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!,
                 withError error: Error) {
        guard (error as NSError).code != NSURLErrorCancelled, !challenge else { return }
        message.stringValue = "Не удалось открыть сайт. Проверьте подключение и повторите вход."
    }

    @objc private func save() { checkAccount(saveIfConfirmed: true) }

    private func checkAccount(saveIfConfirmed: Bool) {
        guard canSave, !checking else { return }
        let generation = pageGeneration
        checking = true
        saveButton.isEnabled = false
        web.evaluateJavaScript(LoginNavigation.signedInPage, in: nil, in: .defaultClient) { result in
            guard self.pageGeneration == generation, self.canSave else { return }
            self.checking = false
            let signedIn = (try? result.get()) as? Bool == true
            self.saveButton.title = signedIn ? "Сохранить вход" : "Проверить вход"
            self.saveButton.isEnabled = true
            guard signedIn else {
                if saveIfConfirmed { self.message.stringValue = "Сайт ещё не подтвердил вход. Войдите в аккаунт и попробуйте снова." }
                return
            }
            self.message.stringValue = "Сайт подтвердил вход. Нажмите «Сохранить вход», чтобы использовать аккаунт в Фонотеке."
            guard saveIfConfirmed else { return }
            self.saveButton.isEnabled = false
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

// CommandContext terminates us on ordinary cancellation. This watcher also
// closes the private login window if the process that owns the pipe crashes.
private func watchParent() -> DispatchSourceProcess {
    let owner = getppid()
    guard owner > 1 else { exit(2) }
    let source = DispatchSource.makeProcessSource(identifier: owner, eventMask: .exit, queue: .global())
    source.setRegistrationHandler { if getppid() != owner { exit(2) } }
    source.setEventHandler { exit(2) }
    source.resume()
    return source
}

#if LOGIN_POLICY_TESTS
runLoginPolicyTests()
#else
var output = stat()
guard fstat(STDOUT_FILENO, &output) == 0, (output.st_mode & S_IFMT) == S_IFIFO,
      CommandLine.arguments.count == 2,
      let raw = loginURLs[CommandLine.arguments[1]], let url = URL(string: raw) else { exit(1) }

let owner = watchParent()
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
    withExtendedLifetime((controller, owner)) { app.run() }
}
#endif
