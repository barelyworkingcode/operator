#if os(iOS)
import Contacts
import EventKit
import Foundation
import OperatorCore
import UIKit

/// Runs Voice Mode's device requests against this phone's Calendar, Reminders and Contacts (apps/native/README.md, Device protocol).
final class AppleDeviceBridge: @unchecked Sendable {
    private let events = EKEventStore()
    private let contacts = CNContactStore()

    private enum Kind: String { case calendar, reminders, contacts }

    private struct Failure: Error { let text: String }

    func run(_ r: DeviceRequest) async -> DeviceResult {
        do {
            return DeviceResult(id: r.id, ok: true, result: try await result(r))
        } catch let f as Failure {
            return DeviceResult(id: r.id, ok: false, error: f.text)
        } catch {
            return DeviceResult(id: r.id, ok: false, error: error.localizedDescription)
        }
    }

    private func result(_ r: DeviceRequest) async throws -> JSONValue {
        switch r.op {
        case "calendar.events":
            try await allow(.calendar)
            let from = try date(r, "from"), to = try date(r, "to")
            let found = events.events(matching: events.predicateForEvents(withStart: from, end: to, calendars: nil))
                .sorted { $0.startDate < $1.startDate }.prefix(100)
            return .array(found.map { e in
                .object([
                    "id": .string(e.eventIdentifier ?? ""), "title": .string(e.title ?? ""),
                    "start": .string(Self.text(e.startDate)), "end": .string(Self.text(e.endDate)),
                    "all_day": .bool(e.isAllDay), "calendar": .string(e.calendar?.title ?? ""),
                ])
            })
        case "calendar.add":
            try await allow(.calendar)
            let e = EKEvent(eventStore: events)
            e.title = try string(r, "title")
            e.startDate = try date(r, "start")
            e.endDate = try date(r, "end")
            e.calendar = try calendar(r.args["calendar"]?.stringValue, for: .event, kind: "calendar")
            try events.save(e, span: .thisEvent, commit: true)
            return .object(["id": .string(e.eventIdentifier ?? "")])
        case "reminders.list":
            try await allow(.reminders)
            var lists: [EKCalendar]?
            if let name = r.args["list"]?.stringValue { lists = [try calendar(name, for: .reminder, kind: "list")] }
            let found = await withCheckedContinuation { (k: CheckedContinuation<[JSONValue], Never>) in
                events.fetchReminders(matching: events.predicateForIncompleteReminders(withDueDateStarting: nil, ending: nil, calendars: lists)) { items in
                    k.resume(returning: (items ?? []).prefix(100).map { m in
                        .object([
                            "id": .string(m.calendarItemIdentifier), "title": .string(m.title ?? ""),
                            "completed": .bool(m.isCompleted), "list": .string(m.calendar?.title ?? ""),
                        ])
                    })
                }
            }
            return .array(found)
        case "reminders.add":
            try await allow(.reminders)
            let m = EKReminder(eventStore: events)
            m.title = try string(r, "title")
            m.calendar = try calendar(r.args["list"]?.stringValue, for: .reminder, kind: "list")
            try events.save(m, commit: true)
            return .object(["id": .string(m.calendarItemIdentifier)])
        case "reminders.complete":
            try await allow(.reminders)
            let id = try string(r, "reminder")
            guard let m = events.calendarItem(withIdentifier: id) as? EKReminder else { throw Failure(text: "no reminder \(id)") }
            m.isCompleted = true
            try events.save(m, commit: true)
            return .object(["id": .string(id)])
        case "contacts.find":
            try await allow(.contacts)
            let keys: [CNKeyDescriptor] = [
                CNContactFormatter.descriptorForRequiredKeys(for: .fullName),
                CNContactPhoneNumbersKey as CNKeyDescriptor, CNContactEmailAddressesKey as CNKeyDescriptor,
            ]
            let found = try contacts.unifiedContacts(matching: CNContact.predicateForContacts(matchingName: try string(r, "query")), keysToFetch: keys)
            return .array(found.prefix(20).map { c in
                .object([
                    "name": .string(CNContactFormatter.string(from: c, style: .fullName) ?? ""),
                    "phones": .array(c.phoneNumbers.map { Self.labeled($0.label, $0.value.stringValue) }),
                    "emails": .array(c.emailAddresses.map { Self.labeled($0.label, $0.value as String) }),
                ])
            })
        case "":
            throw Failure(text: "bad request")
        default:
            throw Failure(text: "unknown op \(r.op)")
        }
    }

    /// Asks for access the first time, only while the app is on screen; a prompt on a locked phone would never be seen.
    private func allow(_ kind: Kind) async throws {
        let off = Failure(text: "\(kind.rawValue) access is off: allow it in iOS Settings › Operator")
        let undecided: Bool
        switch kind {
        case .calendar, .reminders:
            switch EKEventStore.authorizationStatus(for: kind == .calendar ? .event : .reminder) {
            case .fullAccess: return
            case .notDetermined: undecided = true
            default: throw off
            }
        case .contacts:
            switch CNContactStore.authorizationStatus(for: .contacts) {
            case .notDetermined: undecided = true
            case .denied, .restricted: throw off
            default: return
            }
        }
        guard undecided else { return }
        let active = await MainActor.run { UIApplication.shared.applicationState == .active }
        guard active else { throw Failure(text: "open Operator on the phone to allow \(kind.rawValue) access") }
        let granted: Bool
        switch kind {
        case .calendar: granted = (try? await events.requestFullAccessToEvents()) ?? false
        case .reminders: granted = (try? await events.requestFullAccessToReminders()) ?? false
        case .contacts: granted = (try? await contacts.requestAccess(for: .contacts)) ?? false
        }
        if !granted { throw off }
    }

    private func calendar(_ name: String?, for type: EKEntityType, kind: String) throws -> EKCalendar {
        if let name {
            guard let c = events.calendars(for: type).first(where: { $0.title == name }) else { throw Failure(text: "no \(kind) named \(name)") }
            return c
        }
        let fallback = type == .event ? events.defaultCalendarForNewEvents : events.defaultCalendarForNewReminders()
        guard let c = fallback else { throw Failure(text: "no default \(kind)") }
        return c
    }

    private func string(_ r: DeviceRequest, _ key: String) throws -> String {
        guard let s = r.args[key]?.stringValue, !s.isEmpty else { throw Failure(text: "missing \(key)") }
        return s
    }

    private func date(_ r: DeviceRequest, _ key: String) throws -> Date {
        let s = try string(r, key)
        guard let d = Self.parse(s) else { throw Failure(text: "bad date in \(key)") }
        return d
    }

    private static func parse(_ s: String) -> Date? {
        let f = ISO8601DateFormatter()
        if let d = f.date(from: s) { return d }
        f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return f.date(from: s)
    }

    private static func text(_ d: Date) -> String {
        let f = ISO8601DateFormatter()
        f.timeZone = .current
        return f.string(from: d)
    }

    private static func labeled(_ label: String?, _ value: String) -> JSONValue {
        .object(["label": .string(label.map { CNLabeledValue<NSString>.localizedString(forLabel: $0) } ?? ""), "value": .string(value)])
    }
}
#endif
