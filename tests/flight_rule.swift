import Foundation

@main
private enum FlightRuleTests {
    static func main() throws {
        guard CommandLine.arguments.count == 2 else { fatalError("expected public suffix list path") }
        let list = try FlightPublicSuffixList(contentsOf: URL(fileURLWithPath: CommandLine.arguments[1]))
        precondition(list.registrableDomain(for: "www.example.co.uk") == "example.co.uk")
        precondition(list.registrableDomain(for: "assets.user.github.io") == "user.github.io")
        precondition(list.registrableDomain(for: "github.io") == nil)
        precondition(list.registrableDomain(for: "a.b.ck") == "a.b.ck")
        precondition(list.registrableDomain(for: "x.www.ck") == "www.ck")
        precondition(list.registrableDomain(for: "example.not-a-real-tld") == nil)

        let emojiPolicy = "⛓️‍💥 US-WARP"
        let policies = ["AI #1's", " 保持空格 ", emojiPolicy, "含,逗号", "safe\u{202E}evil"]
        let domain = try FlightRuleBuilder(host: "Docs.Example.Co.UK.", policies: policies, publicSuffixList: list)
        precondition(domain.host == .domain("docs.example.co.uk"))
        let exact = try domain.preview(policy: "AI #1's")
        let spaced = try domain.preview(policy: " 保持空格 ")
        let suffix = try domain.preview(policy: "AI #1's", mode: .registrableSuffix)
        precondition(exact == "- 'DOMAIN,docs.example.co.uk,AI #1''s'")
        precondition(spaced == "- 'DOMAIN,docs.example.co.uk, 保持空格 '")
        precondition(suffix == "- 'DOMAIN-SUFFIX,example.co.uk,AI #1''s'")
        let emoji = try domain.preview(policy: emojiPolicy)
        precondition(emoji == "- 'DOMAIN,docs.example.co.uk,⛓️‍💥 US-WARP'")
        expect(.policyRequired) { _ = try domain.preview(policy: nil) }
        expect(.unknownPolicy) { _ = try domain.preview(policy: "未列出的策略") }
        expect(.invalidPolicy) { _ = try domain.preview(policy: "含,逗号") }
        expect(.invalidPolicy) { _ = try domain.preview(policy: "safe\u{202E}evil") }

        let ipv4 = try FlightRuleBuilder(host: "192.0.2.8", policies: ["DIRECT"])
        let ipv4Preview = try ipv4.preview(policy: "DIRECT")
        precondition(ipv4Preview == "- 'IP-CIDR,192.0.2.8/32,DIRECT,no-resolve'")
        let ipv6 = try FlightRuleBuilder(host: "[2001:DB8::8]", policies: ["节点选择"])
        let ipv6Preview = try ipv6.preview(policy: "节点选择")
        precondition(ipv6Preview == "- 'IP-CIDR6,2001:db8::8/128,节点选择,no-resolve'")
        expect(.suffixUnavailable) { _ = try ipv6.preview(policy: "节点选择", mode: .registrableSuffix) }
        expectBuilder(.invalidHost, host: "999.999.1.1")
        expectBuilder(.invalidHost, host: " bad.example")
        print("Flight rule tests passed")
    }

    private static func expect(_ expected: FlightRuleError, _ operation: () throws -> Void) {
        do { try operation(); preconditionFailure("expected \(expected)") }
        catch let error as FlightRuleError { precondition(error == expected) }
        catch { preconditionFailure("unexpected error: \(error)") }
    }

    private static func expectBuilder(_ expected: FlightRuleError, host: String) {
        do {
            _ = try FlightRuleBuilder(host: host, policies: [])
            preconditionFailure("expected \(expected)")
        } catch let error as FlightRuleError {
            precondition(error == expected)
        } catch {
            preconditionFailure("unexpected error: \(error)")
        }
    }
}
