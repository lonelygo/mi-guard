import Combine
import Foundation

@MainActor
final class ExitMapController: ObservableObject {
    @Published private(set) var data: ExitMapReport?
    @Published private(set) var busy = false
    @Published private(set) var surveying = false
    @Published private(set) var problem: String?
    @Published private(set) var notice: String?

    private let loader = ExitProbeSubprocessLoader()
    private var operation: ExitProbeCancellable?
    private var generation = UUID()
    private var focusedID: String?
    private var activeSource: ExitProbeSource?

    func close(_ source: ExitProbeSource) {
        if activeSource == source { reset() }
    }

    func reset() {
        stop()
        data = nil
        focusedID = nil
        activeSource = nil
        problem = nil
        notice = nil
    }

    func refreshVisible(_ source: ExitProbeSource) {
        guard !busy else { return }
        refresh(source, event: focusedID, notice: notice)
    }

    func stop() {
        generation = UUID()
        operation?.cancel()
        operation = nil
        busy = false
        surveying = false
    }

    func refresh(_ source: ExitProbeSource, event: String? = nil, notice: String? = nil) {
        if activeSource != source { reset() }
        activeSource = source
        guard !surveying || event != nil else { return }
        focusedID = event
        self.notice = notice
        run(source, arguments: event.map { ["--event", $0] } ?? []) { [weak self] (result: Result<ExitMapReport, Error>) in
            switch result {
            case .success(let report): self?.data = report
            case .failure(let error): self?.problem = error.localizedDescription
            }
        }
    }

    func survey(_ group: ExitMapReport.Group, source: ExitProbeSource) {
        guard !busy, data?.canSurvey(group) == true else { return }
        notice = nil
        run(source, arguments: ["--survey", "-g", group.name]) { [weak self] (result: Result<ExitSurvey, Error>) in
            let text: String
            switch result {
            case .success(let summary):
                text = "\(group.name) 已检查 \(summary.checked)/\(summary.total) · Google 未确认 \(summary.unknown) · 无 IP \(summary.withoutIP)"
            case .failure(let error): text = error.localizedDescription
            }
            self?.refresh(source, notice: text)
        }
    }

    private func run<T: Decodable & Sendable>(_ source: ExitProbeSource, arguments: [String],
                                              completion: @escaping @MainActor (Result<T, Error>) -> Void) {
        stop()
        let id = generation
        busy = true
        surveying = arguments.contains("--survey")
        problem = nil
        let options = ["exit-map"] + (source.configURL.map { ["-c", $0.path] } ?? []) + arguments
        do {
            operation = try loader.launch(executable: source.readerURL, arguments: options, decode: T.self) { [weak self] result in
                Task { @MainActor in
                    guard let self, id == self.generation else { return }
                    self.stop()
                    completion(result)
                }
            }
        } catch {
            stop()
            problem = error.localizedDescription
        }
    }
}
