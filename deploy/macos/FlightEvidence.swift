import Combine
import Foundation

struct FlightEvidenceSource: Hashable, Sendable {
    let readerURL: URL
    let configURL: URL?

    init(readerURL: URL, configURL: URL?) {
        self.readerURL = readerURL.standardizedFileURL
        self.configURL = configURL?.standardizedFileURL
    }
}

struct FlightEvidenceRequest: Hashable, Sendable {
    let source: FlightEvidenceSource
    let horizon: FlightHorizon
    let group: String?
    var matchKey: String? = nil
    var matchPage: Int = 0

    var range: String { horizon == .today ? "day" : horizon.rawValue }
}

enum FlightEvidenceCommand {
    static func arguments(for request: FlightEvidenceRequest) -> [String] {
        var arguments = ["map-context"]
        if let configURL = request.source.configURL {
            arguments += ["-c", configURL.path]
        }
        arguments += ["--range", request.range]
        if let key = request.matchKey {
            arguments += ["--match-route", key, "--match-page", String(request.matchPage)]
        } else if let group = request.group, !group.isEmpty {
            arguments += ["--group", group]
        }
        return arguments
    }
}

struct FlightEvidenceContext: Decodable, Hashable, Sendable {
    struct Period: Decodable, Hashable, Sendable {
        let start: Date?
        let end: Date?
    }

    struct Routing: Decodable, Hashable, Sendable {
        let source: String?
        let destinations: [Destination]

        init(from decoder: Decoder) throws {
            let values = try decoder.container(keyedBy: CodingKeys.self)
            source = try values.decodeIfPresent(String.self, forKey: .source)
            destinations = try values.decodeIfPresent([Destination].self, forKey: .destinations) ?? []
        }

        private enum CodingKeys: String, CodingKey { case source, destinations }
    }

    struct Destination: Decodable, Hashable, Identifiable, Sendable {
        let id: String
        let name: String
        let kind: String
        let groupType: String?
        let selectable: Bool

        init(from decoder: Decoder) throws {
            let values = try decoder.container(keyedBy: CodingKeys.self)
            id = try values.decode(String.self, forKey: .id)
            name = try values.decodeIfPresent(String.self, forKey: .name) ?? id
            kind = try values.decodeIfPresent(String.self, forKey: .kind) ?? "group"
            groupType = try values.decodeIfPresent(String.self, forKey: .groupType)
            selectable = try values.decodeIfPresent(Bool.self, forKey: .selectable) ?? false
        }

        private enum CodingKeys: String, CodingKey { case id, name, kind, groupType, selectable }
    }

    struct ManagedRoute: Decodable, Hashable, Sendable {
        struct Current: Decodable, Hashable, Sendable {
            let node: String?
            let provider: String?
            let scope: String?
            let verified: Bool?
        }

        struct Benchmark: Decodable, Hashable, Sendable {
            let profile: String
            let streams: Int?
            let medianMbps: Double?
            let sampleCount: Int?
            let httpDelayMs: Double?
            let bandwidthAt: Date?
            let measuredAt: Date?

            init(from decoder: Decoder) throws {
                let values = try decoder.container(keyedBy: CodingKeys.self)
                profile = try values.decodeIfPresent(String.self, forKey: .profile) ?? "unknown"
                streams = try values.decodeIfPresent(Int.self, forKey: .streams)
                medianMbps = try values.decodeIfPresent(Double.self, forKey: .medianMbps)
                sampleCount = try values.decodeIfPresent(Int.self, forKey: .sampleCount)
                httpDelayMs = try values.decodeIfPresent(Double.self, forKey: .httpDelayMs)
                bandwidthAt = try values.decodeIfPresent(Date.self, forKey: .bandwidthAt)
                measuredAt = try values.decodeIfPresent(Date.self, forKey: .measuredAt)
            }

            private enum CodingKeys: String, CodingKey {
                case profile, streams, medianMbps, sampleCount, httpDelayMs, bandwidthAt, measuredAt
            }
        }

        let group: String
        let chain: String?
        let mode: String?
        let current: Current?
        let benchmark: Benchmark?
    }

    struct Decisions: Decodable, Hashable, Sendable {
        let presentationCount: Int
        let retainedCount: Int?
        let retainedAutomaticSwitchCount: Int
        let truncated: Bool
        let items: [Decision]

        init(from decoder: Decoder) throws {
            let values = try decoder.container(keyedBy: CodingKeys.self)
            items = try values.decodeIfPresent([Decision].self, forKey: .items) ?? []
            presentationCount = try values.decodeIfPresent(Int.self, forKey: .presentationCount) ?? items.count
            retainedCount = try values.decodeIfPresent(Int.self, forKey: .retainedCount)
            retainedAutomaticSwitchCount = try values.decodeIfPresent(Int.self, forKey: .retainedAutomaticSwitchCount) ?? 0
            truncated = try values.decodeIfPresent(Bool.self, forKey: .truncated) ?? false
        }

        private enum CodingKeys: String, CodingKey {
            case presentationCount, retainedCount, retainedAutomaticSwitchCount, truncated, items
        }
    }

    struct Decision: Decodable, Hashable, Sendable, Identifiable {
        let timestamp: Date
        let group: String
        let source: String
        let action: String
        let before: String?
        let after: String?
        let trigger: String?
        let reason: String?

        var id: String {
            [timestamp.ISO8601Format(), group, source, action, before ?? "", after ?? ""].joined(separator: "|")
        }
    }

    struct Missing: Decodable, Hashable, Sendable, Identifiable {
        let scope: String
        let group: String?
        let code: String
        let message: String?

        var id: String { [scope, group ?? "", code].joined(separator: "|") }
    }

    let generatedAt: Date?
    let range: String
    let period: Period?
    let routing: Routing
    let managedRoutes: [ManagedRoute]
    let decisions: Decisions
    let missing: [Missing]
    let matchHistory: FlightMatchHistory?

    init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        generatedAt = try values.decodeIfPresent(Date.self, forKey: .generatedAt)
        range = try values.decodeIfPresent(String.self, forKey: .range) ?? "live"
        period = try values.decodeIfPresent(Period.self, forKey: .period)
        routing = try values.decodeIfPresent(Routing.self, forKey: .routing) ?? Routing(destinations: [])
        managedRoutes = try values.decodeIfPresent([ManagedRoute].self, forKey: .managedRoutes) ?? []
        decisions = try values.decodeIfPresent(Decisions.self, forKey: .decisions) ?? Decisions()
        missing = try values.decodeIfPresent([Missing].self, forKey: .missing) ?? []
        matchHistory = try values.decodeIfPresent(FlightMatchHistory.self, forKey: .matchHistory)
    }

    private enum CodingKeys: String, CodingKey {
        case generatedAt, range, period, routing, managedRoutes, decisions, missing, matchHistory
    }

    static func decode(_ data: Data) throws -> FlightEvidenceContext {
        let decoder = JSONDecoder()
        decoder.dateDecodingStrategy = .custom { decoder in
            let value = try decoder.singleValueContainer()
            let text = try value.decode(String.self)
            let format = Date.ISO8601FormatStyle(includingFractionalSeconds: text.contains("."))
            guard let date = try? format.parse(text) else {
                throw DecodingError.dataCorruptedError(in: value, debugDescription: "Expected an RFC 3339 timestamp")
            }
            return date
        }
        return try decoder.decode(Self.self, from: data)
    }
}

private extension FlightEvidenceContext.Routing {
    init(destinations: [FlightEvidenceContext.Destination]) {
        source = nil
        self.destinations = destinations
    }
}

private extension FlightEvidenceContext.Decisions {
    init() {
        presentationCount = 0
        retainedCount = nil
        retainedAutomaticSwitchCount = 0
        truncated = false
        items = []
    }
}

protocol FlightEvidenceCancellable: AnyObject {
    func cancel()
}

protocol FlightEvidenceLoading {
    @discardableResult func load(_ request: FlightEvidenceRequest,
                                 completion: @escaping (Result<FlightEvidenceContext, Error>) -> Void) throws
        -> FlightEvidenceCancellable
}

enum FlightEvidenceError: LocalizedError {
    case failed(Int32, String)
    case empty

    var errorDescription: String? {
        switch self {
        case let .failed(status, detail):
            return detail.isEmpty ? "证据读取进程已退出（状态 \(status)）。" : detail
        case .empty:
            return "证据读取进程未返回数据。"
        }
    }
}

final class FlightEvidenceSubprocessLoader: FlightEvidenceLoading {
    @discardableResult func load(_ request: FlightEvidenceRequest,
                                 completion: @escaping (Result<FlightEvidenceContext, Error>) -> Void) throws
        -> FlightEvidenceCancellable {
        let process = Process()
        let stdout = Pipe(), stderr = Pipe()
        process.executableURL = request.source.readerURL
        process.arguments = FlightEvidenceCommand.arguments(for: request)
        process.standardOutput = stdout
        process.standardError = stderr
        let token = FlightEvidenceProcess(process: process)
        try process.run()
        DispatchQueue.global(qos: .userInitiated).async {
            let (output, diagnostics) = readHelperOutput(process, stdout: stdout, stderr: stderr)
            guard !token.isCancelled else { return }
            if process.terminationStatus != 0 {
                let detail = String(data: diagnostics, encoding: .utf8)?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
                completion(.failure(FlightEvidenceError.failed(process.terminationStatus, detail)))
            } else if output.isEmpty {
                completion(.failure(FlightEvidenceError.empty))
            } else {
                completion(Result { try FlightEvidenceContext.decode(output) })
            }
        }
        return token
    }
}

// A probe can log a notification while the same process emits a JSON
// result. Drain both descriptors concurrently, keeping diagnostics separate.
func readHelperOutput(_ process: Process, stdout: Pipe, stderr: Pipe) -> (Data, Data) {
    let errorGroup = DispatchGroup()
    let errorBuffer = HelperDiagnosticBuffer()
    errorGroup.enter()
    DispatchQueue.global(qos: .utility).async {
        errorBuffer.replace(with: stderr.fileHandleForReading.readDataToEndOfFile())
        errorGroup.leave()
    }
    let output = stdout.fileHandleForReading.readDataToEndOfFile()
    process.waitUntilExit()
    errorGroup.wait()
    return (output, errorBuffer.value)
}

private final class HelperDiagnosticBuffer {
    private let lock = NSLock()
    private var data = Data()

    var value: Data {
        lock.lock()
        defer { lock.unlock() }
        return data
    }

    func replace(with data: Data) {
        lock.lock()
        self.data = data
        lock.unlock()
    }
}

private final class FlightEvidenceProcess: FlightEvidenceCancellable {
    private let lock = NSLock()
    private var process: Process?
    private var cancelled = false

    init(process: Process) { self.process = process }

    var isCancelled: Bool {
        lock.lock()
        defer { lock.unlock() }
        return cancelled
    }

    func cancel() {
        lock.lock()
        cancelled = true
        let active = process
        process = nil
        lock.unlock()
        if active?.isRunning == true { active?.terminate() }
    }

    deinit { cancel() }
}

@MainActor
final class FlightEvidenceController: ObservableObject {
    @Published private(set) var revision = 0
    @Published private(set) var loadingRequest: FlightEvidenceRequest?
    @Published private(set) var error: String?

    private let loader: FlightEvidenceLoading
    private var cache: [FlightEvidenceRequest: FlightEvidenceContext] = [:]
    private var task: FlightEvidenceCancellable?
    private var generation = 0

    init(loader: FlightEvidenceLoading = FlightEvidenceSubprocessLoader()) {
        self.loader = loader
    }

    func context(for request: FlightEvidenceRequest) -> FlightEvidenceContext? { cache[request] }

    func load(_ request: FlightEvidenceRequest) {
        if cache[request] != nil {
            loadingRequest = nil
            error = nil
            return
        }
        guard loadingRequest != request else { return }
        cancel(clearError: false)
        generation += 1
        let token = generation
        loadingRequest = request
        error = nil
        do {
            task = try loader.load(request) { [weak self] result in
                DispatchQueue.main.async { self?.receive(result, request: request, generation: token) }
            }
        } catch {
            loadingRequest = nil
            self.error = error.localizedDescription
        }
    }

    func cancel(clearError: Bool = true) {
        generation += 1
        task?.cancel()
        task = nil
        loadingRequest = nil
        if clearError { error = nil }
    }

    func invalidate(_ requests: [FlightEvidenceRequest]) {
        cancel()
        for request in requests { cache[request] = nil }
        revision += 1
    }

    private func receive(_ result: Result<FlightEvidenceContext, Error>, request: FlightEvidenceRequest,
                         generation token: Int) {
        guard token == generation else { return }
        task = nil
        loadingRequest = nil
        switch result {
        case let .success(context):
            if request.matchKey != nil { cache.removeAll() }
            cache[request] = context
            error = nil
            revision += 1
        case let .failure(error):
            self.error = error.localizedDescription
        }
    }
}
