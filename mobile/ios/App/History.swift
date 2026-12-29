import SwiftUI

struct HistoryItem: Identifiable, Equatable, Sendable {
    let chat: Chat
    let message: Message
    let author: String
    let file: FileState?
    var id: String { chat.id + "/" + message.id }
    var mine: Bool { message.author == chat.device }
}

struct HistoryRequest: Equatable {
    let session: Int
    let chats: [Chat]
    let scope: String?
    var filter = HistoryFilter()
    var pages = 1

    init(directory: ChatDirectory, scope: String?, filter: HistoryFilter = .init(), pages: Int, session: Int = 0) {
        self.session = session
        self.scope = scope
        chats = directory.chats.filter { directory.membership($0) != nil && (scope == nil || $0.id == scope) }
        self.filter = filter
        self.pages = pages
    }

    func load(using model: SampleModel) async throws -> HistoryBatch {
        var batch = HistoryBatch(removed: scope != nil && chats.isEmpty)
        // Bound fan-out and keep each cursor and author list scoped to its own chat.
        try await withThrowingTaskGroup(of: HistoryBatch.self) { group in
            var remaining = chats.makeIterator()
            func enqueue() {
                guard let chat = remaining.next() else { return }
                group.addTask { try await load(chat, using: model) }
            }
            for _ in 0..<min(3, chats.count) { enqueue() }
            while let part = try await group.next() {
                batch.items.append(contentsOf: part.items)
                batch.more = batch.more || part.more
                if scope != nil && part.removed { batch.removed = true }
                enqueue()
            }
        }
        batch.items.sort {
            if $0.message.timeMs == $1.message.timeMs { return $0.id < $1.id }
            return $0.message.timeMs < $1.message.timeMs
        }
        return batch
    }

    private func load(_ chat: Chat, using model: SampleModel) async throws -> HistoryBatch {
        let status = try await model.read(DeviceStatus.self, at: chat.path + "/status")
        guard !status.removed, status.id == chat.device,
              status.devices.contains(where: { $0.id == status.id && $0.active }) else { return HistoryBatch(removed: true) }
        var messages: [Message] = []
        var more = false
        var before: String?
        for _ in 0..<pages {
            let path = filter.path(chat: chat, before: before, limit: chats.count > 1 ? 12 : 40)
            let page = try await model.read(Page.self, at: path)
            messages.append(contentsOf: page.messages)
            more = page.more
            guard more, let first = page.messages.first?.id, before != first else { break }
            before = first
        }
        var files: [String: FileState] = [:]
        if messages.contains(where: { $0.file != nil }) {
            let list = try await model.read(FileState.List.self, at: chat.path + "/files")
            for file in list.files { files[file.id] = file }
        }
        let local = await model.directory?.local?.title ?? String(localized: "This device")
        return HistoryBatch(items: messages.map {
            HistoryItem(chat: chat, message: $0, author: $0.author == chat.device ? local : status.author($0.author), file: files[$0.id])
        }, more: more, removed: false)
    }
}

struct HistoryBatch: Equatable, Sendable {
    var items: [HistoryItem] = []
    var more = false
    var removed = false
}

@MainActor
final class HistoryLoader: ObservableObject {
    @Published private(set) var batch = HistoryBatch()
    @Published private(set) var loading = true
    @Published private(set) var failed = false
    @Published var pages = 1
    @Published private(set) var paging = false

    func nextPage() {
        guard batch.more, !loading, !paging else { return }
        paging = true
        pages += 1
    }

    @Published var selected: HistoryItem?
    private var previous: HistoryRequest?

    func begin(_ request: HistoryRequest) {
        let reset = previous?.filter != request.filter || previous?.scope != request.scope
        if reset {
            batch = HistoryBatch()
            loading = true
            paging = false
            selected = nil
        } else {
            let valid = Dictionary(uniqueKeysWithValues: request.chats.map { ($0.id, $0) })
            batch.items.removeAll { valid[$0.chat.id]?.device != $0.chat.device }
            if let item = selected, valid[item.chat.id]?.device != item.chat.device ||
                valid[item.chat.id]?.isDissolved != item.chat.isDissolved { selected = nil }
        }
        previous = request
    }

    func apply(_ updated: HistoryBatch) {
        if batch != updated { batch = updated }
        if let selected {
            if let current = updated.items.first(where: { $0.id == selected.id }) {
                if current != selected { self.selected = current }
            } else if updated.removed || !updated.more {
                self.selected = nil
            }
        }
        failed = false
        paging = false
        loading = false
    }

    func watch(_ request: HistoryRequest, using model: SampleModel) async {
        begin(request)
        if !request.filter.term.isEmpty { try? await Task.sleep(for: .milliseconds(240)) }
        while !Task.isCancelled {
            do {
                let updated = try await request.load(using: model)
                try Task.checkCancellation()
                apply(updated)
                // The native directory reports a new revision for message,
                // file and device changes, restarting the scoped task.
                return
            } catch is CancellationError {
                if Task.isCancelled { return }
                try? await Task.sleep(for: .milliseconds(120))
            } catch {
                guard !Task.isCancelled else { return }
                failed = true
                paging = false
                loading = false
                try? await Task.sleep(for: .seconds(3))
            }
        }
    }
}

struct HistoryPage: View {
    @EnvironmentObject private var model: SampleModel
    @StateObject private var loader = HistoryLoader()
    @State private var filter = HistoryFilter()
    let directory: ChatDirectory
    let scope: String?

    var body: some View {
        let request = HistoryRequest(directory: directory, scope: scope, filter: filter,
                                     pages: loader.pages, session: model.historySession)
        VStack(spacing: 0) {
            SearchControls(filter: $filter).padding(.horizontal, 20)
            PaddedPage {
                if loader.loading { ProgressView().frame(maxWidth: .infinity) }
                if loader.failed {
                    Text("Could not load history. Retrying…").foregroundStyle(Color.muted)
                } else if scope != nil && (loader.batch.removed || request.chats.isEmpty) {
                    Text("This device is no longer paired.").foregroundStyle(Color.muted)
                } else if loader.batch.items.isEmpty && !loader.loading {
                    VStack(spacing: 15) {
                        Image(systemName: "magnifyingglass").font(.largeTitle).foregroundStyle(Color.muted)
                        Text("No matching messages").font(.headline)
                        if filter.active { Button("Clear filters") { filter = .init() }.buttonStyle(SecondaryButtonStyle()) }
                    }.padding(.top, 60).frame(maxWidth: .infinity)
                } else if filter.category == .media {
                    gallery
                } else {
                    if !filter.active { Text("Recent history").font(.footnote).foregroundStyle(Color.muted) }
                    ForEach(loader.batch.items.reversed()) { item in
                        Button { loader.selected = item } label: {
                            result(item)
                        }.buttonStyle(.plain)
                    }
                }
                if loader.batch.more && !request.chats.isEmpty && !loader.batch.removed {
                    Button("Show more") { loader.nextPage() }.buttonStyle(SecondaryButtonStyle())
                        .frame(maxWidth: .infinity).disabled(loader.loading || loader.paging)
                }
            }.padding(.top, 14)
        }
        .frame(maxWidth: 760)
        .navigationTitle(scope.flatMap(directory.chat)?.title ?? String(localized: "Search chat history"))
        .onChange(of: filter) { _ in loader.pages = 1 }
        .task(id: model.directory == nil ? nil : request) {
            guard model.directory != nil else { return }
            await loader.watch(request, using: model)
        }
        .sheet(item: $loader.selected) { MessageReader(item: $0) }
    }

    private func result(_ item: HistoryItem) -> some View {
        HStack(spacing: 13) {
            if let file = item.message.file {
                AttachmentIcon(name: file)
            } else {
                Image(systemName: filter.category == .link ? "link" : "text.bubble")
                    .font(.title3).frame(width: 38, height: 42).foregroundStyle(Color.controlInk)
            }
            VStack(alignment: .leading, spacing: 7) {
                Text(verbatim: item.message.summary).font(.headline).lineLimit(2)
                Text(verbatim: (scope == nil ? item.chat.title + " · " : "") + item.author)
                    .font(.footnote).foregroundStyle(Color.muted).lineLimit(1)
            }
            Spacer(minLength: 0)
            VStack(alignment: .trailing, spacing: 7) {
                Text(item.message.date, format: .dateTime.month(.defaultDigits).day())
                if let file = item.file { Text(verbatim: file.formatted) }
            }.font(.caption).foregroundStyle(Color.muted)
        }.padding(.vertical, 5).contentShape(Rectangle())
            .overlay(alignment: .bottom) { Rectangle().fill(Color.primary.opacity(0.1)).frame(height: 0.5).padding(.leading, 51).offset(y: 9) }
    }

    private var gallery: some View {
        let grouped = Dictionary(grouping: loader.batch.items.reversed()) { item in
            MediaSection(chat: item.chat.id, day: Calendar.current.startOfDay(for: item.message.date))
        }
        return ForEach(grouped.keys.sorted(), id: \.self) { key in
            HStack {
                if scope == nil { Text(verbatim: directory.chat(key.chat)?.title ?? "") }
                Text(key.day, style: .date)
            }.font(.footnote.weight(.medium)).foregroundStyle(Color.muted)
            LazyVGrid(columns: [GridItem(.adaptive(minimum: 98), spacing: 4)], spacing: 4) {
                ForEach(grouped[key] ?? []) { item in
                    Button { loader.selected = item } label: {
                        Color.field.aspectRatio(1, contentMode: .fit)
                            .overlay { AttachmentImage(item: item) }.clipped()
                    }.accessibilityLabel(item.message.summary)
                }
            }.clipShape(RoundedRectangle(cornerRadius: 16))
        }
    }

    private struct MediaSection: Hashable, Comparable {
        let chat: String
        let day: Date
        static func < (lhs: Self, rhs: Self) -> Bool {
            lhs.day == rhs.day ? lhs.chat < rhs.chat : lhs.day > rhs.day
        }
    }
}
