import Foundation

// swiftc -D LOGIN_POLICY_TESTS cmd/tracker-login/{main,LoginPolicyTests}.swift -o /tmp/login-policy-tests
func runLoginPolicyTests() {
    for host in ["kinozal.me", "rutracker.org"] {
        checkLoginFrames(host: host)
    }
    let control = LoginNavigation(trackerHost: "nnmclub.to")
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
