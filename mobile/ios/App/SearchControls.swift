import SwiftUI

enum Category: String, CaseIterable, Identifiable {
    case file, media, link, music

    var id: String { rawValue }
    var title: LocalizedStringKey {
        switch self {
        case .file: return "Files"
        case .media: return "Photos & Videos"
        case .link: return "Links"
        case .music: return "Music"
        }
    }
    var symbol: String {
        switch self {
        case .file: return "doc"
        case .media: return "photo"
        case .link: return "link"
        case .music: return "music.note"
        }
    }
}

struct HistoryFilter: Equatable {
    var category: Category?
    var day: Date?
    var query = ""

    var term: String { query.trimmingCharacters(in: .whitespacesAndNewlines) }
    var active: Bool { category != nil || day != nil || !term.isEmpty }
}

struct SearchControls: View {
    @Binding var filter: HistoryFilter
    @State private var calendarOpen = false
    @State private var date = Date()
    @FocusState private var focused: Bool

    var body: some View {
        VStack(spacing: 4) {
            ViewThatFits(in: .horizontal) {
                HStack(spacing: 7) { tokens; input.frame(minWidth: 100) }
                VStack(alignment: .leading, spacing: 8) {
                    HStack { tokens }
                    input
                }
            }
            .padding(10).frame(minHeight: 46).background(Color.field, in: RoundedRectangle(cornerRadius: 14))
            .overlay(RoundedRectangle(cornerRadius: 14).stroke(focused ? Color.hop : .clear, lineWidth: 1))
            ViewThatFits(in: .horizontal) {
                HStack(spacing: 8) { categories }
                ScrollView(.horizontal, showsIndicators: false) { HStack(spacing: 22) { categories } }
            }
            Divider()
        }
        .onAppear { focused = true }
        .sheet(isPresented: $calendarOpen) {
            NavigationStack {
                ScrollView {
                    DatePicker("Date", selection: $date, displayedComponents: .date)
                        .datePickerStyle(.graphical).tint(.hop).padding()
                    Button("Any date") { filter.day = nil; calendarOpen = false }.buttonStyle(SecondaryButtonStyle())
                }
                .navigationTitle("Find by Date").navigationBarTitleDisplayMode(.inline)
                .toolbar {
                    ToolbarItem(placement: .cancellationAction) {
                        SheetButton("Cancel", icon: "xmark") { calendarOpen = false }
                    }
                    ToolbarItem(placement: .navigationBarTrailing) {
                        SheetButton("Done", icon: "checkmark") { filter.day = date; calendarOpen = false }
                    }
                }
            }
        }
    }

    @ViewBuilder private var tokens: some View {
        if let category = filter.category {
            token(Text(category.title), icon: category.symbol) { filter.category = nil }
        }
        if let day = filter.day {
            token(Text(day, format: .dateTime.month(.defaultDigits).day()), icon: "calendar") { filter.day = nil }
        }
        if filter.day == nil && filter.category == nil {
            Image(systemName: "magnifyingglass").foregroundStyle(Color.muted)
        }
    }

    private func token(_ label: Text, icon: String, remove: @escaping () -> Void) -> some View {
        Button(action: remove) {
            HStack(spacing: 5) {
                Image(systemName: icon)
                label.fontWeight(.medium)
                Image(systemName: "xmark").font(.caption2.bold())
            }.font(.footnote).padding(7)
                .background(.secondary.opacity(0.16), in: RoundedRectangle(cornerRadius: 9))
        }.buttonStyle(.plain).accessibilityHint("Remove filter")
    }

    private var input: some View {
        HStack(spacing: 6) {
            TextField("Search", text: $filter.query).focused($focused).tint(.hop)
                .textInputAutocapitalization(.never).autocorrectionDisabled().submitLabel(.search)
            if !filter.query.isEmpty {
                Button { filter.query = "" } label: {
                    Image(systemName: "xmark.circle.fill").foregroundStyle(Color.muted)
                }.accessibilityLabel("Clear search")
            }
        }
    }

    @ViewBuilder private var categories: some View {
        ForEach(Category.allCases) { category in
            let selected = filter.category == category
            categoryButton(category.title, selected: selected) { filter.category = selected ? nil : category }
            Spacer(minLength: 0)
        }
        categoryButton("Date", selected: filter.day != nil) {
            focused = false
            date = filter.day ?? Date()
            calendarOpen = true
        }
    }

    private func categoryButton(_ label: LocalizedStringKey, selected: Bool, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Text(label).font(.subheadline.weight(.medium)).fixedSize().frame(minHeight: 44)
                .foregroundStyle(selected ? Color.hop : .muted)
                .overlay(alignment: .bottom) {
                    if selected { Capsule().fill(Color.hop).frame(height: 2).padding(.horizontal, 4) }
                }
        }.accessibilityAddTraits(selected ? .isSelected : [])
    }
}
