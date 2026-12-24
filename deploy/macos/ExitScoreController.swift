import Combine
import Foundation

enum ScoreTab: String, CaseIterable {
    case nodes = "节点", addresses = "公网 IP", switches = "换线", stability = "长连接"
}

@MainActor
final class ExitScoreController: ObservableObject {
    @Published private(set) var board: ExitScoreBoard?
    @Published private(set) var loading = false
    @Published private(set) var surveying = false
    @Published private(set) var testing = false
    @Published private(set) var days = 7
    @Published private(set) var errorText: String?
    @Published private(set) var report: String?
    @Published private(set) var groupID = ""
    @Published var tab = ScoreTab.nodes
    @Published var scope = StabilityScope.latest
    @Published private(set) var manualRound: StabilityRound?
    @Published private(set) var focusedRouteID: String?
    private var pendingRouteID: String?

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
        groupID = ""
        tab = .nodes
        scope = .latest
        manualRound = nil
        focusedRouteID = nil
        pendingRouteID = nil
    }

    func open(_ input: ExitProbeSource) {
        if source != input {
            reset()
            source = input
        }
        refresh()
    }

    func selectGroup(_ id: String) {
        guard !surveying else { return }
        groupID = id
        report = nil
        manualRound = nil
        focusedRouteID = nil
        pendingRouteID = nil
        scope = .latest
        if tab != .stability || board?.groups.first(where: { $0.id == id })?.path == "final" {
            tab = .nodes
        }
    }

    func focusRecovery(_ id: String, source input: ExitProbeSource) {
        if source != input { reset(); source = input }
        pendingRouteID = id
        manualRound = nil
        refresh()
    }

    private func display(_ value: ExitScoreBoard) {
        board = value
        if !value.groups.contains(where: { $0.id == groupID }) {
            groupID = value.groups.first?.id ?? ""
            manualRound = nil
            focusedRouteID = nil
            if value.groups.first?.path == "final" { tab = .nodes }
        }
        if let id = pendingRouteID {
            pendingRouteID = nil
            guard let group = value.groups.first(where: { $0.nodes.contains { $0.review?.routeID == id } }) else {
                report = "未找到通知对应的节点或静默记录，请核对配置和历史保留时间。"
                return
            }
            selectGroup(group.id)
            tab = .stability
            focusedRouteID = id
        }
    }

    func changeWindow(_ value: Int) {
        guard days != value, !surveying else { return }
        days = value
        if tab == .stability { scope = .period }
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
        if !preservingReport { report = nil; manualRound = nil }
        do {
            operation = try loader.launch(executable: input.readerURL, arguments: arguments(input),
                                          decode: ExitScoreBoard.self) { [weak self] result in
                Task { @MainActor in
                    guard let self, self.generation == id else { return }
                    self.operation = nil
                    self.loading = false
                    switch result {
                    case .success(let board): self.display(board)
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
        manualRound = nil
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
        manualRound = nil
        focusedRouteID = nil
        surveying = true
        report = ping == 0 ? "正在测试静默连接，生产选线保持不变。" : "正在测试周期 PING 保活，生产选线保持不变。"
        errorText = nil
        var args = ["stability", "--probe", "--report", "-g", group.name, "--ping-interval", "\(ping)s"]
        if let config = input.configURL { args += ["-c", config.path] }
        do {
            operation = try loader.launch(executable: input.readerURL, arguments: args,
                                          decode: StabilityReport.self) { [weak self] result in
                Task { @MainActor in
                    guard let self, self.generation == id else { return }
                    self.operation = nil
                    self.loading = false
                    self.testing = false
                    self.surveying = false
                    switch result {
                    case .success(let report):
                        if let batch = StabilityRound(manual: report.readings, group: group.name, ping: ping) {
                            self.groupID = group.id
                            self.manualRound = batch
                            self.scope = .latest
                            self.tab = .stability
                            self.report = report.warning
                        } else {
                            self.report = "未收到同组同轮的完整测试结果，请核对历史记录。"
                        }
                    case .failure(let error):
                        self.report = error.localizedDescription
                        self.scope = .period
                        self.tab = .stability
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
        if testing { scope = .period; tab = .stability }
        testing = false
        report = "已停止探测，保留已完成的记录。"
        refresh(preservingReport: true)
    }
}
