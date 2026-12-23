import Combine
import Foundation

@MainActor
final class ExitScoreController: ObservableObject {
    @Published private(set) var board: ExitScoreBoard?
    @Published private(set) var loading = false
    @Published private(set) var surveying = false
    @Published private(set) var testing = false
    @Published private(set) var days = 7
    @Published private(set) var errorText: String?
    @Published private(set) var report: String?

    private let loader = ExitProbeSubprocessLoader()
    private var source: ExitProbeSource?
    private var operation: ExitProbeCancellable?
    private var generation = UUID()

    func reset() {
        generation = UUID()
        operation?.cancel()
        operation = nil
        source = nil
        board = nil
        loading = false
        surveying = false
        testing = false
        errorText = nil
        report = nil
    }

    func open(_ input: ExitProbeSource) {
        if source != input {
            reset()
            source = input
        }
        refresh()
    }

    func changeWindow(_ value: Int) {
        guard days != value, !surveying else { return }
        days = value
        operation?.cancel()
        loading = false
        board = nil
        refresh()
    }

    private func arguments(_ input: ExitProbeSource) -> [String] {
        ["scoreboard", "--days", String(days)] + (input.configURL.map { ["-c", $0.path] } ?? [])
    }

    func refresh(preservingReport: Bool = false) {
        guard let input = source, !loading else { return }
        let id = UUID()
        generation = id
        loading = true
        errorText = nil
        if !preservingReport { report = nil }
        do {
            operation = try loader.launch(executable: input.readerURL, arguments: arguments(input),
                                          decode: ExitScoreBoard.self) { [weak self] result in
                Task { @MainActor in
                    guard let self, self.generation == id else { return }
                    self.operation = nil
                    self.loading = false
                    switch result {
                    case .success(let board): self.board = board
                    case .failure(let error): self.errorText = error.localizedDescription
                    }
                }
            }
        } catch { loading = false; errorText = error.localizedDescription }
    }

    func survey(_ group: ExitScoreGroup) {
        guard let input = source, !loading, group.canSurvey, group.path == "direct" else { return }
        let id = UUID()
        generation = id
        loading = true
        surveying = true
        report = nil
        errorText = nil
        do {
            operation = try loader.launch(executable: input.readerURL, arguments: arguments(input) + ["--survey", "-g", group.name],
                                          decode: ExitSurvey.self) { [weak self] result in
                Task { @MainActor in
                    guard let self, self.generation == id else { return }
                    self.operation = nil
                    self.loading = false
                    self.surveying = false
                    switch result {
                    case .success(let summary):
                        self.report = "\(group.name) 补测 \(summary.checked)/\(summary.total) · Google 未确认 \(summary.unknown) · 无 IP \(summary.withoutIP)"
                    case .failure(let error): self.report = error.localizedDescription
                    }
                    self.refresh(preservingReport: true)
                }
            }
        } catch { loading = false; surveying = false; errorText = error.localizedDescription }
    }

    func testStability(_ group: ExitScoreGroup, ping: Int) {
        guard let input = source, !loading, group.live, group.path != "final" else { return }
        let id = UUID()
        generation = id
        loading = true
        testing = true
        surveying = true
        report = ping == 0 ? "正在测试静默连接，生产选线保持不变。" : "正在测试周期 PING 保活，生产选线保持不变。"
        errorText = nil
        var args = ["stability", "--probe", "-g", group.name, "--ping-interval", "\(ping)s"]
        if let config = input.configURL { args += ["-c", config.path] }
        do {
            operation = try loader.launch(executable: input.readerURL, arguments: args,
                                          decode: [StabilityReading].self) { [weak self] result in
                Task { @MainActor in
                    guard let self, self.generation == id else { return }
                    self.operation = nil
                    self.loading = false
                    self.testing = false
                    self.surveying = false
                    switch result {
                    case .success(let rows):
                        let count = rows.filter { $0.outcome == "ok" }.count
                        self.report = "\(group.name) · \(rows.count) 次长连接探测，\(count) 次通过。展开节点查看详情。"
                    case .failure(let error): self.report = error.localizedDescription
                    }
                    self.refresh(preservingReport: true)
                }
            }
        } catch {
            loading = false
            testing = false
            surveying = false
            report = nil
            errorText = error.localizedDescription
        }
    }

    func cancelSurvey() {
        guard surveying else { return }
        generation = UUID()
        operation?.cancel()
        operation = nil
        loading = false
        surveying = false
        testing = false
        report = "已停止探测，保留已完成的记录。"
        refresh(preservingReport: true)
    }
}
