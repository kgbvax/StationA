import XCTest
@testable import HFTVCore

final class FocusIdleTests: XCTestCase {
    private let t0 = Date(timeIntervalSince1970: 1_000_000)

    func testFocusHidesTenSecondsAfterTheLastInput() {
        var f = FocusIdle(now: t0)
        XCTAssertTrue(f.shown(at: t0.addingTimeInterval(9.9)))
        XCTAssertFalse(f.shown(at: t0.addingTimeInterval(10)))
        f.input(at: t0.addingTimeInterval(5))
        XCTAssertTrue(f.shown(at: t0.addingTimeInterval(14.9)))
    }

    func testAPressActsWhileTheFocusShows() {
        let f = FocusIdle(now: t0)
        XCTAssertTrue(f.pressAllowed(at: t0.addingTimeInterval(1)))
    }

    func testAPressOnHiddenFocusSendsNothing() {
        let f = FocusIdle(now: t0)
        XCTAssertFalse(f.pressAllowed(at: t0.addingTimeInterval(20)))
    }

    func testThePressThatBringsTheFocusBackSendsNothing() {
        var f = FocusIdle(now: t0)
        let wake = t0.addingTimeInterval(20)
        f.input(at: wake)
        XCTAssertFalse(f.pressAllowed(at: wake.addingTimeInterval(0.1)))
        XCTAssertTrue(f.pressAllowed(at: wake.addingTimeInterval(0.5)))
    }

    func testInputWhileShownDoesNotBlockPresses() {
        var f = FocusIdle(now: t0)
        f.input(at: t0.addingTimeInterval(2))
        XCTAssertTrue(f.pressAllowed(at: t0.addingTimeInterval(2.1)))
    }
}
