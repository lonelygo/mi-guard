import AppKit
import Combine
import Foundation

struct ExitProbeSource: Hashable, Sendable {
    let readerURL: URL
    let configURL: URL?

    init(readerURL: URL, configURL: URL?) {
        self.readerURL = readerURL.standardizedFileURL
        self.configURL = configURL?.standardizedFileURL
    }
}

struct ExitProbeRequest: Hashable, Sendable {
    let source: ExitProbeSource
    let group: String
    let chain: String
    let node: String?
    var includeGoogleCountry = false
}

enum ExitProbeCommand {
    static func inventoryArguments(source: ExitProbeSource) -> [String] {
        arguments(source: source) + ["--list"]
    }

    static func observationArguments(request: ExitProbeRequest) -> [String] {
        var result = arguments(source: request.source) + ["-g", request.group]
        if let node = request.node, !node.isEmpty {
            result += ["--node", node]
        } else if request.includeGoogleCountry {
            result.append("--google-country")
        }
        return result
    }

    private static func arguments(source: ExitProbeSource) -> [String] {
        var result = ["egress"]
        if let configURL = source.configURL { result += ["-c", configURL.path] }
        return result
    }
}

protocol ExitProbeCancellable: AnyObject { func cancel() }

protocol ExitProbeLoading {
    @discardableResult func loadInventory(source: ExitProbeSource,
                                          completion: @escaping (Result<ExitProbeInventory, Error>) -> Void) throws
        -> ExitProbeCancellable
    @discardableResult func loadObservation(request: ExitProbeRequest,
                                            completion: @escaping (Result<ExitObservation, Error>) -> Void) throws
        -> ExitProbeCancellable
}

enum ExitProbeError: LocalizedError {
    case failed(Int32, String)
    case empty

    var errorDescription: String? {
        switch self {
        case let .failed(status, detail):
            return detail.isEmpty ? "出口查询进程已退出（状态 \(status)）。" : detail
        case .empty:
            return "出口查询没有返回数据。"
        }
    }
}

final class ExitProbeSubprocessLoader: ExitProbeLoading {
    @discardableResult func loadInventory(source: ExitProbeSource,
                                          completion: @escaping (Result<ExitProbeInventory, Error>) -> Void) throws
        -> ExitProbeCancellable {
        try launch(executable: source.readerURL, arguments: ExitProbeCommand.inventoryArguments(source: source),
                   decode: ExitProbeInventory.self, completion: completion)
    }

    @discardableResult func loadObservation(request: ExitProbeRequest,
                                            completion: @escaping (Result<ExitObservation, Error>) -> Void) throws
        -> ExitProbeCancellable {
        try launch(executable: request.source.readerURL, arguments: ExitProbeCommand.observationArguments(request: request),
                   decode: ExitObservation.self, completion: completion)
    }

    func launch<Value: Decodable>(executable: URL, arguments: [String], decode: Value.Type,
                                          completion: @escaping (Result<Value, Error>) -> Void) throws
        -> ExitProbeCancellable {
        let process = Process()
        let outputPipe = Pipe()
        process.executableURL = executable
        process.arguments = arguments
        // The helper emits one JSON document on success or one safe diagnostic
        // on failure, so one pipe avoids duplicate stream-draining machinery.
        process.standardOutput = outputPipe
        process.standardError = outputPipe
        let token = ExitProbeProcess(process: process)
        try process.run()
        DispatchQueue.global(qos: .userInitiated).async {
            let output = outputPipe.fileHandleForReading.readDataToEndOfFile()
            process.waitUntilExit()
            guard !token.isCancelled else { return }
            if process.terminationStatus != 0 {
                let detail = String(decoding: output.prefix(1024), as: UTF8.self)
                    .trimmingCharacters(in: .whitespacesAndNewlines)
                completion(.failure(ExitProbeError.failed(process.terminationStatus, detail)))
            } else if output.isEmpty {
                completion(.failure(ExitProbeError.empty))
            } else {
                completion(Result { try DashboardSnapshot.decoder.decode(Value.self, from: output) })
            }
        }
        return token
    }
}

private final class ExitProbeProcess: ExitProbeCancellable {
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
final class ExitInspectorController: ObservableObject {
    @Published private(set) var revision = 0
    @Published private(set) var controlling: String?
    @Published private(set) var controlError: (group: String, message: String)?
    private var controlTask: ExitProbeCancellable?
    private var controlGeneration = UUID()
    @Published private(set) var inventory: ExitProbeInventory?
    @Published private(set) var inventoryLoading = false
    @Published private(set) var inventoryError: String?
    @Published private(set) var loadingRequest: ExitProbeRequest?

    private let loader: ExitProbeLoading
    private var inventorySource: ExitProbeSource?
    private var observations: [ExitProbeRequest: ExitObservation] = [:]
    private var errors: [ExitProbeRequest: String] = [:]
    private var inventoryTask: ExitProbeCancellable?
    private var observationTask: ExitProbeCancellable?
    private var inventoryGeneration = 0
    private var observationGeneration = 0

    init(loader: ExitProbeLoading = ExitProbeSubprocessLoader()) { self.loader = loader }

    func observation(for request: ExitProbeRequest) -> ExitObservation? { observations[request] }
    func error(for request: ExitProbeRequest) -> String? { errors[request] }

    func loadInventory(_ source: ExitProbeSource, force: Bool = false) {
        if !force, inventorySource == source, inventory != nil { return }
        inventoryTask?.cancel()
        inventoryTask = nil
        inventorySource = source
        inventory = nil
        inventoryError = nil
        inventoryLoading = true
        inventoryGeneration += 1
        let token = inventoryGeneration
        do {
            inventoryTask = try loader.loadInventory(source: source) { [weak self] result in
                DispatchQueue.main.async { self?.receiveInventory(result, source: source, generation: token) }
            }
        } catch {
            inventoryLoading = false
            inventoryError = error.localizedDescription
        }
    }

    func observe(_ request: ExitProbeRequest, completion: (() -> Void)? = nil) {
        observationTask?.cancel()
        observationTask = nil
        observationGeneration += 1
        let token = observationGeneration
        loadingRequest = request
        errors[request] = nil
        do {
            observationTask = try loader.loadObservation(request: request) { [weak self] result in
                DispatchQueue.main.async {
                    guard let self, token == self.observationGeneration else { return }
                    self.observationTask = nil
                    self.loadingRequest = nil
                    switch result {
                    case let .success(observation):
                        if self.matches(observation, request: request) {
                            self.observations[request] = observation
                            self.errors[request] = nil
                            completion?()
                        } else {
                            self.observations[request] = nil
                            self.errors[request] = "出口查询返回了其他线路或节点，结果未采用。"
                        }
                    case let .failure(error):
                        self.observations[request] = nil
                        self.errors[request] = error.localizedDescription
                    }
                    self.revision += 1
                }
            }
        } catch {
            loadingRequest = nil
            errors[request] = error.localizedDescription
            revision += 1
        }
    }

    func setControl(_ group: LedgerGroup, source: ExitProbeSource, mode: String,
                    duration: String? = nil, allowRecovery: Bool = false, completion: @escaping () -> Void) {
        guard controlling == nil, group.effectiveRole == .managed else { return }
        var args = ["control", "-g", group.name, "--mode", mode]
        if let config = source.configURL { args += ["-c", config.path] }
        if mode == "pin" {
            guard let duration, !group.node.isEmpty else { return }
            args += ["--for", duration, "--expected", group.node]
            if allowRecovery { args.append("--allow-hard-failure") }
        }
        let id = UUID()
        controlGeneration = id
        controlling = group.name
        controlError = nil
        do {
            controlTask = try ExitProbeSubprocessLoader().launch(executable: source.readerURL, arguments: args,
                                                                 decode: SelectorControl.self) { [weak self] result in
                DispatchQueue.main.async {
                    guard let self, self.controlGeneration == id else { return }
                    self.controlTask = nil
                    self.controlling = nil
                    if case let .failure(error) = result {
                        self.controlError = (group.name, error.localizedDescription)
                    }
                    completion()
                }
            }
        } catch {
            controlling = nil
            controlError = (group.name, error.localizedDescription)
        }
    }

    func reset() {
        controlGeneration = UUID()
        controlTask?.cancel()
        controlTask = nil
        controlling = nil
        controlError = nil
        inventoryGeneration += 1
        observationGeneration += 1
        inventoryTask?.cancel()
        observationTask?.cancel()
        inventoryTask = nil
        observationTask = nil
        inventorySource = nil
        inventory = nil
        observations = [:]
        errors = [:]
        inventoryLoading = false
        inventoryError = nil
        loadingRequest = nil
        revision += 1
    }

    private func receiveInventory(_ result: Result<ExitProbeInventory, Error>, source: ExitProbeSource,
                                  generation token: Int) {
        guard token == inventoryGeneration, source == inventorySource else { return }
        inventoryTask = nil
        inventoryLoading = false
        switch result {
        case let .success(value):
            inventory = value
            inventoryError = nil
        case let .failure(error):
            inventory = nil
            inventoryError = error.localizedDescription
        }
        revision += 1
    }

    private func matches(_ observation: ExitObservation, request: ExitProbeRequest) -> Bool {
        observation.group == request.group && observation.chainName == request.chain
            && (request.node == nil || observation.node == request.node)
    }
}
