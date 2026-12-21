import Combine
import Foundation

enum FlightActionOperation: String, Codable, CaseIterable, Sendable {
    case plan
    case quick
    case bench
    case select
}

struct FlightActionRequest: Hashable, Sendable {
    let source: FlightEvidenceSource
    let group: String
    let operation: FlightActionOperation
    let node: String?
    let token: String?
}

enum FlightActionCommand {
    static func arguments(for request: FlightActionRequest) -> [String] {
        var arguments = ["map-action"]
        if let configURL = request.source.configURL { arguments += ["-c", configURL.path] }
        arguments += ["-g", request.group, "--op", request.operation.rawValue]
        if let node = request.node, !node.isEmpty { arguments += ["--node", node] }
        if let token = request.token, !token.isEmpty { arguments += ["--token", token] }
        return arguments
    }
}

struct FlightActionIssue: Decodable, Hashable, Sendable {
    let code: String
    let message: String
    let retryable: Bool?

    init(from decoder: Decoder) throws {
        if let text = try? decoder.singleValueContainer().decode(String.self) {
            code = "action-error"
            message = text
            retryable = nil
            return
        }
        let values = try decoder.container(keyedBy: CodingKeys.self)
        code = try values.decodeIfPresent(String.self, forKey: .code) ?? "action-error"
        message = try values.decodeIfPresent(String.self, forKey: .message) ?? code
        retryable = try values.decodeIfPresent(Bool.self, forKey: .retryable)
    }

    private enum CodingKeys: String, CodingKey { case code, message, retryable }

    var displayMessage: String {
        switch code {
        case "stale", "stale-preview": return "组状态已变化，请刷新预览。"
        case "insufficient-quota": return "本期剩余额度不足，测速未执行；请刷新计划查看最新预算。"
        case "quota-unavailable": return "无法读取本期剩余额度，测速未执行。"
        case "node-not-found": return "目标节点已不在当前候选中，请刷新预览。"
        case "country-blocked": return "Google 条款地区不符或无法确认，已保留原节点。可在线路选用中查看详情。"
        case "group-not-found": return "当前配置中已找不到这个组。"
        case "preview-required": return "执行前需要重新打开并确认操作预览。"
        default: return message
        }
    }
}

struct FlightActionPlan: Decodable, Hashable, Sendable {
    struct Follower: Decodable, Hashable, Sendable {
        let group: String
        let type: String
        let current: String?
        let selectable: Bool
    }

    let schema: String
    let op: String
    let query: String?
    let group: String
    let chain: String?
    let type: String
    let current: String?
    let nodes: [String]
    let selectableNodes: [String]
    let follower: Follower?
    let quickBytes: Int64
    let benchStreams: Int
    let bytesPerStream: Int64
    let groupBytes: Int64
    let remainingBytes: Int64?
    let allowOverBudget: Bool
    let token: String
    let error: FlightActionIssue?
    let measurementNotice: String?
    let selectionNotice: String?
    let googleCountry: String?
    let countryReserve: Int64?

    init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        schema = try values.decodeIfPresent(String.self, forKey: .schema) ?? "map-action/v1"
        op = try values.decodeIfPresent(String.self, forKey: .op) ?? "plan"
        query = try values.decodeIfPresent(String.self, forKey: .query)
        group = try values.decode(String.self, forKey: .group)
        chain = try values.decodeIfPresent(String.self, forKey: .chain)
        type = try values.decodeIfPresent(String.self, forKey: .type) ?? "unknown"
        current = try values.decodeIfPresent(String.self, forKey: .current)
        nodes = try values.decodeIfPresent([String].self, forKey: .nodes) ?? []
        selectableNodes = try values.decodeIfPresent([String].self, forKey: .selectableNodes) ?? []
        follower = try values.decodeIfPresent(Follower.self, forKey: .follower)
        quickBytes = try values.decodeIfPresent(Int64.self, forKey: .quickBytes) ?? 0
        benchStreams = try values.decodeIfPresent(Int.self, forKey: .benchStreams) ?? 0
        bytesPerStream = try values.decodeIfPresent(Int64.self, forKey: .bytesPerStream) ?? 0
        groupBytes = try values.decodeIfPresent(Int64.self, forKey: .groupBytes) ?? 0
        remainingBytes = try values.decodeIfPresent(Int64.self, forKey: .remainingBytes)
        allowOverBudget = try values.decodeIfPresent(Bool.self, forKey: .allowOverBudget) ?? false
        token = try values.decodeIfPresent(String.self, forKey: .token) ?? ""
        error = try values.decodeIfPresent(FlightActionIssue.self, forKey: .error)
        measurementNotice = try values.decodeIfPresent(String.self, forKey: .measurementNotice)
        selectionNotice = try values.decodeIfPresent(String.self, forKey: .selectionNotice)
        googleCountry = try values.decodeIfPresent(String.self, forKey: .googleCountry)
        countryReserve = try values.decodeIfPresent(Int64.self, forKey: .countryReserve)
    }

    private enum CodingKeys: String, CodingKey {
        case schema, op, query, group, chain, type, current, nodes, selectableNodes, follower
        case quickBytes, benchStreams, bytesPerStream, groupBytes, remainingBytes, allowOverBudget, token, error
        case measurementNotice, selectionNotice, googleCountry, countryReserve
    }

    func canAfford(_ cost: Int64) -> Bool {
        guard cost > 0, let remainingBytes, remainingBytes >= 0 else { return false }
        return allowOverBudget || cost <= remainingBytes
    }

    var canAffordSelection: Bool {
        guard googleCountry != nil else { return true }
        guard let countryReserve else { return false }
        return canAfford(countryReserve)
    }

    var isManualSelector: Bool {
        type.caseInsensitiveCompare("select") == .orderedSame || type.caseInsensitiveCompare("selector") == .orderedSame
    }
}

struct FlightActionProgress: Decodable, Hashable, Sendable {
    let schema: String
    let event: String
    let op: String
    let completed: Int
    let total: Int
    let node: String?
    let phase: String?
}

struct FlightActionResult: Decodable, Hashable, Sendable {
    struct Sample: Decodable, Hashable, Identifiable, Sendable {
        let node: String
        let mbps: Double?
        let latencyMS: Double?
        let bytes: Int64
        let error: FlightActionIssue?

        var id: String { node }
    }

    struct Selection: Decodable, Hashable, Identifiable, Sendable {
        let group: String
        let before: String?
        let after: String?
        let action: String
        let reason: String?

        var id: String { [group, before ?? "", after ?? "", action].joined(separator: "|") }
    }

    let schema: String
    let event: String
    let op: String
    let group: String
    let status: String
    let samples: [Sample]
    let selections: [Selection]
    let error: FlightActionIssue?

    init(from decoder: Decoder) throws {
        let values = try decoder.container(keyedBy: CodingKeys.self)
        schema = try values.decodeIfPresent(String.self, forKey: .schema) ?? "map-action/v1"
        event = try values.decodeIfPresent(String.self, forKey: .event) ?? "result"
        op = try values.decode(String.self, forKey: .op)
        group = try values.decode(String.self, forKey: .group)
        status = try values.decodeIfPresent(String.self, forKey: .status) ?? "completed"
        samples = try values.decodeIfPresent([Sample].self, forKey: .samples) ?? []
        selections = try values.decodeIfPresent([Selection].self, forKey: .selections) ?? []
        error = try values.decodeIfPresent(FlightActionIssue.self, forKey: .error)
    }

    private enum CodingKeys: String, CodingKey { case schema, event, op, group, status, samples, selections, error }
}

enum FlightActionMessage: Hashable, Sendable {
    case progress(FlightActionProgress)
    case result(FlightActionResult)

    static func decode(_ data: Data) throws -> FlightActionMessage {
        let decoder = JSONDecoder()
        let envelope = try decoder.decode(Envelope.self, from: data)
        switch envelope.event {
        case "progress": return .progress(try decoder.decode(FlightActionProgress.self, from: data))
        case "result": return .result(try decoder.decode(FlightActionResult.self, from: data))
        default:
            throw DecodingError.dataCorrupted(.init(codingPath: [], debugDescription: "Unknown map-action event"))
        }
    }

    private struct Envelope: Decodable { let event: String }
}

protocol FlightActionProcess: AnyObject {
    func requestCancellation()
    func stop()
}

protocol FlightActionLaunching {
    func launch(_ request: FlightActionRequest, receive: @escaping (Data) -> Void,
                failure: @escaping (Error) -> Void, finish: @escaping (Int32) -> Void) throws -> FlightActionProcess
}

final class FlightActionSubprocessLauncher: FlightActionLaunching {
    func launch(_ request: FlightActionRequest, receive: @escaping (Data) -> Void,
                failure: @escaping (Error) -> Void, finish: @escaping (Int32) -> Void) throws -> FlightActionProcess {
        let process = Process()
        let stdout = Pipe(), stderr = Pipe()
        let channel = FlightActionLineChannel(receive: receive, failure: failure)
        process.executableURL = request.source.readerURL
        process.arguments = FlightActionCommand.arguments(for: request)
        process.standardOutput = stdout
        process.standardError = stderr
        stdout.fileHandleForReading.readabilityHandler = { handle in
            let data = handle.availableData
            if !data.isEmpty { channel.append(data) }
        }
        stderr.fileHandleForReading.readabilityHandler = { handle in _ = handle.availableData }
        process.terminationHandler = { task in
            stdout.fileHandleForReading.readabilityHandler = nil
            stderr.fileHandleForReading.readabilityHandler = nil
            channel.append(stdout.fileHandleForReading.readDataToEndOfFile())
            channel.finish()
            finish(task.terminationStatus)
        }
        try process.run()
        return FlightActionSubprocess(process: process, stdout: stdout, stderr: stderr)
    }
}

private final class FlightActionSubprocess: FlightActionProcess {
    private let lock = NSLock()
    private var process: Process?
    private let stdout: Pipe
    private let stderr: Pipe

    init(process: Process, stdout: Pipe, stderr: Pipe) {
        self.process = process
        self.stdout = stdout
        self.stderr = stderr
    }

    func requestCancellation() {
        lock.lock()
        let active = process
        lock.unlock()
        if active?.isRunning == true { active?.interrupt() }
    }

    func stop() {
        lock.lock()
        let active = process
        process = nil
        lock.unlock()
        stdout.fileHandleForReading.readabilityHandler = nil
        stderr.fileHandleForReading.readabilityHandler = nil
        if active?.isRunning == true { active?.terminate() }
    }

    deinit { stop() }
}

private final class FlightActionLineChannel {
    private let lock = NSLock()
    private var buffer = Data()
    private var finished = false
    private let receive: (Data) -> Void
    private let failure: (Error) -> Void

    init(receive: @escaping (Data) -> Void, failure: @escaping (Error) -> Void) {
        self.receive = receive
        self.failure = failure
    }

    func append(_ data: Data) {
        lock.lock()
        guard !finished else { lock.unlock(); return }
        buffer.append(data)
        guard buffer.count <= 8 * 1024 * 1024 else {
            finished = true
            lock.unlock()
            failure(FlightActionControllerError.outputTooLarge)
            return
        }
        var lines: [Data] = []
        while let newline = buffer.firstIndex(of: 0x0A) {
            let line = buffer[..<newline]
            buffer.removeSubrange(...newline)
            if !line.isEmpty { lines.append(Data(line)) }
        }
        lock.unlock()
        lines.forEach(receive)
    }

    func finish() {
        lock.lock()
        guard !finished else { lock.unlock(); return }
        finished = true
        let line = buffer
        buffer.removeAll()
        lock.unlock()
        if !line.isEmpty { receive(line) }
    }
}

enum FlightActionControllerError: LocalizedError {
    case outputTooLarge

    var errorDescription: String? { "线路操作输出超过大小上限。" }
}

@MainActor
final class FlightActionController: ObservableObject {
    @Published private(set) var plan: FlightActionPlan?
    @Published private(set) var progress: FlightActionProgress?
    @Published private(set) var result: FlightActionResult?
    @Published private(set) var problem: String?
    @Published private(set) var running: FlightActionOperation?
    @Published private(set) var cancelling = false

    private let launcher: FlightActionLaunching
    private var process: FlightActionProcess?
    private var generation = 0
    private var receivedResult = false

    init(launcher: FlightActionLaunching = FlightActionSubprocessLauncher()) { self.launcher = launcher }

    func loadPlan(source: FlightEvidenceSource, group: String) {
        start(.init(source: source, group: group, operation: .plan, node: nil, token: nil))
    }

    func execute(_ operation: FlightActionOperation, node: String? = nil, source: FlightEvidenceSource) {
        guard operation != .plan, let plan else { return }
        start(.init(source: source, group: plan.group, operation: operation, node: node, token: plan.token))
    }

    func requestCancellation() {
        guard running != nil, running != .plan else { return }
        cancelling = true
        process?.requestCancellation()
    }

    func stop() {
        generation += 1
        process?.stop()
        process = nil
        running = nil
        cancelling = false
    }

    private func start(_ request: FlightActionRequest) {
        stop()
        generation += 1
        let token = generation
        running = request.operation
        progress = nil
        result = nil
        problem = nil
        cancelling = false
        receivedResult = false
        if request.operation == .plan { plan = nil }
        do {
            process = try launcher.launch(request, receive: { [weak self] line in
                DispatchQueue.main.async { self?.receive(line, request: request, generation: token) }
            }, failure: { [weak self] error in
                DispatchQueue.main.async { self?.fail(error, generation: token) }
            }, finish: { [weak self] status in
                DispatchQueue.main.async { self?.finish(status, generation: token) }
            })
        } catch {
            running = nil
            problem = error.localizedDescription
        }
    }

    private func receive(_ line: Data, request: FlightActionRequest, generation token: Int) {
        guard token == generation else { return }
        do {
            if request.operation == .plan {
                let decoded = try JSONDecoder().decode(FlightActionPlan.self, from: line)
                guard decoded.schema == "map-action/v1", decoded.op == "plan", decoded.group == request.group else {
                    throw DecodingError.dataCorrupted(.init(codingPath: [], debugDescription: "Stale map-action plan"))
                }
                if let issue = decoded.error {
                    problem = issue.displayMessage
                    running = nil
                } else {
                    guard !decoded.token.isEmpty else {
                        throw DecodingError.dataCorrupted(.init(codingPath: [], debugDescription: "Missing map-action preview"))
                    }
                    plan = decoded
                }
            } else {
                switch try FlightActionMessage.decode(line) {
                case let .progress(value):
                    guard value.schema == "map-action/v1", value.op == request.operation.rawValue else {
                        throw DecodingError.dataCorrupted(.init(codingPath: [], debugDescription: "Stale map-action progress"))
                    }
                    progress = value
                case let .result(value):
                    guard value.schema == "map-action/v1", value.group == request.group,
                          value.op == request.operation.rawValue else {
                        throw DecodingError.dataCorrupted(.init(codingPath: [], debugDescription: "Stale map-action result"))
                    }
                    result = value
                    receivedResult = true
                    running = nil
                    cancelling = false
                }
            }
        } catch {
            fail(error, generation: token)
        }
    }

    private func fail(_ error: Error, generation token: Int) {
        guard token == generation else { return }
        problem = error.localizedDescription
        running = nil
        cancelling = false
        process?.stop()
        process = nil
    }

    private func finish(_ status: Int32, generation token: Int) {
        guard token == generation else { return }
        process = nil
        if status != 0, !receivedResult, problem == nil {
            problem = cancelling ? "操作已取消，但帮助程序没有返回最终结果。" : "线路操作进程已退出（状态 \(status)）。"
        } else if running == .plan, plan == nil, problem == nil {
            problem = "线路操作计划未返回数据。"
        }
        running = nil
        cancelling = false
    }
}
