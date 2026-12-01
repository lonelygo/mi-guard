import Darwin
import Foundation

enum FlightRuleMode: String, CaseIterable, Identifiable {
    case exact
    case registrableSuffix

    var id: String { rawValue }
    var title: String { self == .exact ? "精确主机" : "注册域名" }
}

enum FlightRuleHost: Equatable {
    case domain(String)
    case ipv4(String)
    case ipv6(String)

    var value: String {
        switch self {
        case .domain(let value), .ipv4(let value), .ipv6(let value): return value
        }
    }
}

enum FlightRuleError: LocalizedError, Equatable {
    case invalidHost
    case policyRequired
    case unknownPolicy
    case invalidPolicy
    case suffixUnavailable

    var errorDescription: String? {
        switch self {
        case .invalidHost: return "目标不是有效的域名或 IP 地址。"
        case .policyRequired: return "请先明确选择一个策略组。"
        case .unknownPolicy: return "所选策略已不在当前策略列表中。"
        case .invalidPolicy: return "策略名不能包含逗号、换行或控制字符。"
        case .suffixUnavailable: return "无法用离线公共后缀表确定可注册域名。"
        }
    }
}

struct FlightPublicSuffixList {
    private let exact: Set<String>
    private let wildcard: Set<String>
    private let exceptions: Set<String>

    init(contentsOf url: URL) throws {
        try self.init(String(contentsOf: url, encoding: .utf8))
    }

    init(_ contents: String) {
        var exact = Set<String>(), wildcard = Set<String>(), exceptions = Set<String>()
        for rawLine in contents.split(whereSeparator: \.isNewline) {
            let line = rawLine.trimmingCharacters(in: .whitespaces)
            guard !line.isEmpty, !line.hasPrefix("//") else { continue }
            if line.hasPrefix("!") {
                if let value = Self.canonicalDomain(String(line.dropFirst())) { exceptions.insert(value) }
            } else if line.hasPrefix("*.") {
                if let value = Self.canonicalDomain(String(line.dropFirst(2))) { wildcard.insert(value) }
            } else if let value = Self.canonicalDomain(line) {
                exact.insert(value)
            }
        }
        self.exact = exact
        self.wildcard = wildcard
        self.exceptions = exceptions
    }

    func registrableDomain(for domain: String) -> String? {
        guard let canonical = Self.canonicalDomain(domain) else { return nil }
        let labels = canonical.split(separator: ".").map(String.init)
        guard labels.count >= 2 else { return nil }

        var exceptionLabels: Int?
        var ruleLabels = 1 // The prevailing "*" rule.
        var matchedKnownRule = false
        for index in labels.indices {
            let suffix = labels[index...].joined(separator: ".")
            if exceptions.contains(suffix) {
                exceptionLabels = labels.count - index
                matchedKnownRule = true
                break
            }
            if exact.contains(suffix) {
                matchedKnownRule = true
                ruleLabels = max(ruleLabels, labels.count - index)
            }
            if index + 1 < labels.count {
                let wildcardSuffix = labels[(index + 1)...].joined(separator: ".")
                if wildcard.contains(wildcardSuffix) {
                    matchedKnownRule = true
                    ruleLabels = max(ruleLabels, labels.count - index)
                }
            }
        }
        guard matchedKnownRule else { return nil }
        let publicSuffixLabels = exceptionLabels.map { max(1, $0 - 1) } ?? ruleLabels
        guard labels.count > publicSuffixLabels else { return nil }
        return labels.suffix(publicSuffixLabels + 1).joined(separator: ".")
    }

    static func canonicalDomain(_ raw: String) -> String? {
        var value = raw
        while value.last == "." { value.removeLast() }
        guard !value.isEmpty, value.utf8.count <= 253, !value.contains("..") else { return nil }
        var components = URLComponents()
        components.scheme = "https"
        components.host = value
        guard let host = components.url?.host?.lowercased(), !host.isEmpty, !host.contains(":") else { return nil }
        let labels = host.split(separator: ".", omittingEmptySubsequences: false)
        guard labels.allSatisfy({ label in
            !label.isEmpty && label.utf8.count <= 63 && label.first != "-" && label.last != "-" &&
                label.allSatisfy { $0.isASCII && ($0.isLetter || $0.isNumber || $0 == "-") }
        }) else { return nil }
        return host
    }
}

struct FlightRuleBuilder {
    let host: FlightRuleHost
    let policies: [String]
    let publicSuffixList: FlightPublicSuffixList?

    init(host: String, policies: [String], publicSuffixList: FlightPublicSuffixList? = nil) throws {
        self.host = try Self.parseHost(host)
        self.policies = policies
        self.publicSuffixList = publicSuffixList
    }

    var registrableDomain: String? {
        guard case .domain(let domain) = host else { return nil }
        return publicSuffixList?.registrableDomain(for: domain)
    }

    func preview(policy: String?, mode: FlightRuleMode = .exact) throws -> String {
        guard let policy else { throw FlightRuleError.policyRequired }
        guard policies.contains(policy) else { throw FlightRuleError.unknownPolicy }
        guard !policy.isEmpty, !policy.contains(","),
              !policy.unicodeScalars.contains(where: Self.isUnsafePolicyScalar) else {
            throw FlightRuleError.invalidPolicy
        }
        let rule: String
        switch (host, mode) {
        case (.domain(let domain), .exact):
            rule = "DOMAIN,\(domain),\(policy)"
        case (.domain, .registrableSuffix):
            guard let suffix = registrableDomain else { throw FlightRuleError.suffixUnavailable }
            rule = "DOMAIN-SUFFIX,\(suffix),\(policy)"
        case (.ipv4(let address), .exact):
            rule = "IP-CIDR,\(address)/32,\(policy),no-resolve"
        case (.ipv6(let address), .exact):
            rule = "IP-CIDR6,\(address)/128,\(policy),no-resolve"
        case (.ipv4, .registrableSuffix), (.ipv6, .registrableSuffix):
            throw FlightRuleError.suffixUnavailable
        }
        return "- '\(rule.replacingOccurrences(of: "'", with: "''"))'"
    }

    private static func parseHost(_ raw: String) throws -> FlightRuleHost {
        var value = raw
        if value.first == "[", value.last == "]" { value = String(value.dropFirst().dropLast()) }
        guard !value.isEmpty, value == value.trimmingCharacters(in: .whitespacesAndNewlines) else {
            throw FlightRuleError.invalidHost
        }
        var ipv4 = in_addr()
        if value.withCString({ inet_pton(AF_INET, $0, &ipv4) }) == 1 { return .ipv4(value) }
        var ipv6 = in6_addr()
        if value.withCString({ inet_pton(AF_INET6, $0, &ipv6) }) == 1 { return .ipv6(value.lowercased()) }
        if value.allSatisfy({ $0.isNumber || $0 == "." }) { throw FlightRuleError.invalidHost }
        guard let domain = FlightPublicSuffixList.canonicalDomain(value) else { throw FlightRuleError.invalidHost }
        return .domain(domain)
    }

    private static func isUnsafePolicyScalar(_ scalar: Unicode.Scalar) -> Bool {
        let value = scalar.value
        if value <= 0x1F || (0x7F...0x9F).contains(value) || value == 0x2028 || value == 0x2029 { return true }
        if value == 0x061C || value == 0x200E || value == 0x200F { return true }
        return (0x202A...0x202E).contains(value) || (0x2066...0x2069).contains(value)
    }
}

enum FlightRuleResources {
    static let publicSuffixList: FlightPublicSuffixList? = {
        guard let url = Bundle.main.url(forResource: "public_suffix_list", withExtension: "dat") else { return nil }
        return try? FlightPublicSuffixList(contentsOf: url)
    }()
}
