import Combine
import Foundation

@MainActor
final class ExitScoreController: ObservableObject {
    @Published private(set) var board: ExitScoreBoard?
    @Published private(set) var loading = false
    @Published private(set) var surveying = false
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

    func cancelSurvey() {
        guard surveying else { return }
        generation = UUID()
        operation?.cancel()
        operation = nil
        loading = false
        surveying = false
        report = "已停止补测，保留已完成的记录。"
        refresh(preservingReport: true)
    }
}
