import Foundation
import XCTest
@testable import OperatorCore

final class FakeClock: @unchecked Sendable {
    private let lock = NSLock()
    private var t = Date(timeIntervalSince1970: 1_000_000)
    var now: Date { lock.lock(); defer { lock.unlock() }; return t }
    func advance(_ s: TimeInterval) { lock.lock(); t += s; lock.unlock() }
}

final class FakeAuthenticator: Authenticator, @unchecked Sendable {
    private let lock = NSLock()
    private var answers: [Result<Bool, Error>]
    private(set) var asked = 0
    init(_ answers: [Result<Bool, Error>]) { self.answers = answers }

    func authenticate(reason: String) async throws -> Bool {
        let a: Result<Bool, Error> = lock.withLock {
            asked += 1
            return answers.isEmpty ? .success(true) : answers.removeFirst()
        }
        return try a.get()
    }
}

struct NoBiometry: Error, LocalizedError {
    var errorDescription: String? { "biometry is not available" }
}

@MainActor
final class AppLockTests: XCTestCase {
    func make(_ answers: [Result<Bool, Error>] = [], timeout: TimeInterval = AppLock.defaultIdleTimeout) -> (AppLock, FakeClock, FakeAuthenticator) {
        let clock = FakeClock(), auth = FakeAuthenticator(answers)
        return (AppLock(authenticator: auth, idleTimeout: timeout, now: { clock.now }), clock, auth)
    }

    func testStartsLockedAndUnlocksOnce() async {
        let (lock, _, auth) = make()
        XCTAssertEqual(lock.state, .locked)
        XCTAssertEqual(lock.idleTimeout, 15 * 60)
        let ok = await lock.unlock()
        XCTAssertTrue(ok)
        XCTAssertTrue(lock.isUnlocked)
        _ = await lock.unlock()
        XCTAssertEqual(auth.asked, 1, "no second prompt while unlocked")
    }

    func testIdleLocksAtTheTimeout() async {
        let (lock, clock, _) = make()
        var dropped = 0
        lock.onLock = { dropped += 1 }
        await lock.unlock()
        clock.advance(14 * 60)
        lock.check()
        XCTAssertTrue(lock.isUnlocked)
        lock.activity()
        clock.advance(14 * 60)
        lock.check()
        XCTAssertTrue(lock.isUnlocked, "activity restarts the clock")
        XCTAssertEqual(lock.remaining, 60)
        clock.advance(60)
        lock.isArmed = false
        lock.check()
        XCTAssertTrue(lock.isUnlocked, "App Lock off: idle does not lock")
        lock.isArmed = true
        lock.check()
        XCTAssertEqual(lock.state, .locked)
        XCTAssertEqual(dropped, 1)
        XCTAssertNil(lock.remaining)
    }

    func testClosedPastTheTimeoutLocksOnReturn() async {
        let (lock, clock, _) = make()
        await lock.unlock()
        lock.backgrounded()
        clock.advance(5 * 60)
        lock.foregrounded()
        XCTAssertTrue(lock.isUnlocked, "back within the limit")
        lock.backgrounded()
        clock.advance(15 * 60)
        lock.foregrounded()
        XCTAssertEqual(lock.state, .locked)
    }

    func testTheTimeoutIsConfigurable() async {
        let (lock, clock, _) = make(timeout: 60)
        await lock.unlock()
        clock.advance(59)
        lock.check()
        XCTAssertTrue(lock.isUnlocked)
        lock.idleTimeout = 30
        lock.check()
        XCTAssertEqual(lock.state, .locked)
    }

    func testAFailedOrCancelledPromptStaysLocked() async {
        let (lock, _, auth) = make([.success(false), .failure(NoBiometry()), .success(true)])
        var ok = await lock.unlock()
        XCTAssertFalse(ok)
        XCTAssertEqual(lock.state, .locked)
        ok = await lock.unlock()
        XCTAssertFalse(ok)
        XCTAssertEqual(lock.lastError, "biometry is not available")
        ok = await lock.unlock()
        XCTAssertTrue(ok)
        XCTAssertNil(lock.lastError)
        XCTAssertEqual(auth.asked, 3)
    }

    func testActivityWhileLockedDoesNotCount() async {
        let (lock, clock, _) = make(timeout: 60)
        lock.activity()
        clock.advance(120)
        await lock.unlock()
        lock.check()
        XCTAssertTrue(lock.isUnlocked, "the clock starts at the unlock")
    }

    func testLockWhileAskingWins() async {
        let gate = Gate()
        let lock = AppLock(authenticator: gate)
        let asking = Task { await lock.unlock() }
        while lock.state != .unlocking { await Task.yield() }
        lock.lock()
        gate.open()
        let ok = await asking.value
        XCTAssertFalse(ok)
        XCTAssertEqual(lock.state, .locked)
    }
}

final class Gate: Authenticator, @unchecked Sendable {
    private let lock = NSLock()
    private var waiter: CheckedContinuation<Bool, Never>?
    private var opened = false

    func open() {
        lock.lock()
        opened = true
        let w = waiter
        waiter = nil
        lock.unlock()
        w?.resume(returning: true)
    }

    func authenticate(reason: String) async throws -> Bool {
        await withCheckedContinuation { k in
            lock.lock()
            if opened { lock.unlock(); return k.resume(returning: true) }
            waiter = k
            lock.unlock()
        }
    }
}
