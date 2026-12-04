import Foundation
import JavaScriptCore

// swiftc -D LOGIN_POLICY_TESTS cmd/tracker-login/{main,LoginPolicyTests}.swift -o /tmp/login-policy-tests
func runLoginPolicyTests() {
    checkSignedInNavigation()
    checkLoginCookies()
    for host in ["kinozal.me", "rutracker.org", "nnmclub.to"] {
        checkLoginFrames(host: host)
    }
    let control = LoginNavigation(trackerHost: "other.invalid")
    precondition(control.origin(of: URL(string: "https://challenges.cloudflare.com/verify")) == .other)
}

private func checkLoginFrames(host: String) {
    let rules = LoginNavigation(trackerHost: host)
    let tracker = LoginFrame(isMain: true, origin: .tracker)
    let widget = LoginFrame(isMain: false, origin: .challenge)
    let blank = LoginFrame(isMain: false, origin: .other)
    let login = URL(string: "https://\(host)/login.php")!
    let challenge = URL(string: "https://challenges.cloudflare.com/verify")!
    func allowed(_ method: String, _ url: URL, from source: LoginFrame, to target: LoginFrame?, form: Bool = false) -> Bool {
        rules.allows(url: url, method: method, source: source, target: target, form: form)
    }
    precondition(allowed("GET", login, from: tracker, to: tracker))
    precondition(allowed("POST", login, from: tracker, to: tracker, form: true))
    precondition(allowed("GET", challenge, from: tracker, to: blank))
    precondition(allowed("POST", challenge, from: widget, to: widget, form: true))
    precondition(!allowed("POST", challenge, from: tracker, to: widget, form: true))
    precondition(!allowed("GET", challenge, from: tracker, to: widget, form: true))
    precondition(!allowed("POST", challenge, from: blank, to: widget))
    precondition(!allowed("POST", challenge, from: widget, to: blank))
    precondition(!allowed("POST", challenge, from: widget, to: tracker))
    precondition(!allowed("GET", challenge, from: widget, to: tracker))
    precondition(!allowed("POST", login, from: widget, to: tracker, form: true))
    precondition(!allowed("POST", challenge, from: widget, to: nil))
    precondition(!allowed("GET", login, from: widget, to: tracker))
    precondition(rules.origin(of: URL(string: "https://challenges.cloudflare.com:443/")) == .challenge)
    for address in ["http://challenges.cloudflare.com/", "https://challenges.cloudflare.com.evil.invalid/",
                    "https://challenges.cloudflare.com:444/", "https://user@challenges.cloudflare.com/",
                    "https://challenges.cloudflare.com@evil.invalid/", "https://elsewhere.invalid/"] {
        precondition(!allowed("POST", URL(string: address)!, from: widget, to: widget))
    }
    let interstitial = HTTPURLResponse(url: login, statusCode: 403, httpVersion: nil,
                                       headerFields: ["Cf-Mitigated": "challenge"])!
    let forbidden = HTTPURLResponse(url: login, statusCode: 403, httpVersion: nil, headerFields: nil)!
    precondition(LoginNavigation.challenged(interstitial))
    precondition(!LoginNavigation.challenged(forbidden))
}


private func checkSignedInNavigation() {
    let js = JSContext()!
    let fixture = """
        const location = {hostname: 'rutracker.org', origin: 'https://rutracker.org'};
        let username = null;
        let password = false;
        const document = { forms: [], links: [], getElementById: () => username, querySelectorAll: () => password ? [{getClientRects: () => [1]}] : [] };
        function link(path, search, origin = location.origin) {
            document.links = [{origin, pathname: path, search, textContent: 'Выход', closest: () => null}];
        }
        """
    js.evaluateScript(fixture)
    func check(_ input: String, _ expected: Bool) {
        js.evaluateScript(input)
        let actual = js.evaluateScript(LoginNavigation.signedInPage)
        precondition(js.exception == nil && actual?.toBool() == expected, "Состояние входа определено неверно")
    }
    check("link('/forum/viewtopic.php', '?t=123')", false)
    check("link('/forum/login.php', '?logout=false')", false)
    check("link('/forum/login.php', '?logout=true', 'https://other.invalid')", false)
    check("link('/forum/login.php', '?logout=true&sid=fixture')", true)
    check("link('/forum/login.php', '?logout=1')", true)
    check("link('/logout.php', '')", true)
    check("document.links = []; username = {textContent:'Иван', closest: () => null, getClientRects: () => [1]}", true)
    check("location.hostname = 'nnmclub.to'", false)
    check("location.hostname = 'rutracker.org'; username.textContent = ' '", false)
    check("username.textContent = 'Иван'; username.closest = () => ({})", false)
    check("link('/logout.php', '')", true)
    check("password = true", false)
}

private func checkLoginCookies() {
    func cookie(_ name: String, host: String = ".kinozal.me", path: String = "/", expiry: Date? = nil) -> HTTPCookie {
        var properties: [HTTPCookiePropertyKey: Any] = [.name: name, .value: "test", .path: path, .domain: host]
        if let expiry { properties[.expires] = expiry }
        return HTTPCookie(properties: properties)!
    }
    let expires = Date().addingTimeInterval(3600)
    let valid = SessionCookie(cookie("fixture_session", expiry: expires), host: "kinozal.me")
    precondition(valid?.domain == "kinozal.me" && valid?.expires == Int64(expires.timeIntervalSince1970))
    precondition(SessionCookie(cookie("old", expiry: Date(timeIntervalSince1970: 1)), host: "kinozal.me") == nil)
    precondition(SessionCookie(cookie("other", host: "cdn.kinozal.me"), host: "kinozal.me") == nil)
    precondition(SessionCookie(cookie("cf_clearance"), host: "kinozal.me") == nil)
    precondition(SessionCookie(cookie("_ga_test"), host: "kinozal.me") == nil)
}
