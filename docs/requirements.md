# Requirements and their tests

Which tests cover each requirement of
[functional_requirements.md](functional_requirements.md), and which
requirements no test covers. Generated from the tests' doc comments by
`make requirements`; `go test ./tests/` fails when it is out of date.

A test names what it covers in its doc comment: a requirement (FR-006) or
one of its acceptance criteria (AC-006.2), or "(operations)" for what no
requirement covers, such as backups and the broker. Every integration and
end-to-end test names one; unit tests may.

## By requirement

| Requirement | Integration | End to end | Unit |
|:--|:--|:--|:--|
| FR-001 User Registration | TestAccountAPI, TestChangedEmailNeedsConfirming, TestCodesDontWait, TestFailedSignupKeepsItsCode, TestOldSessionsEndOrNothingChanges, TestSignupAPI |  |  |
| FR-002 User Authentication | TestAccessOfAnotherCompany, TestAccountAPI, TestCodeBudget, TestDriverPINReset, TestDriversBehindOneAddress, TestExpiredCodesAreNotSent, TestLinksOfAnotherCompany, TestLockoutStartsAgainAfterExpiry, TestOldSessionsEndOrNothingChanges, TestPasswordResetAPI, TestRateLimits, TestSessionAPI, TestUnconfirmedStaffEmailGetsNoReset, TestWrongAppNeedsTheRightCredential | TestDriverAppInABrowser |  |
| FR-003 Session Management | TestAccountAPI, TestDeactivatedDriverIsSignedOut, TestLiveFeedSessionCheck, TestMe, TestPasswordResetAPI, TestSessionAPI |  |  |
| FR-004 Role-Based Access Control | TestAPIKeysAreTheAdminsAlone, TestAccessOfAnotherCompany, TestDriversAPI, TestLiveUpdatesByRole, TestPeopleOfAnotherCompany, TestStaffRoles, TestTeamAPI |  |  |
| FR-005 Multi-Tenant Isolation | TestAForgottenCompany, TestAnotherCompanysRowsAreRefused, TestBackgroundWorkIsWalledOff, TestBoardOfAnotherCompany, TestCompaniesAreIsolated, TestCountedForEachCompany, TestEveryTableIsWalledOff, TestExportOfAnotherCompany, TestFleetOfAnotherCompany, TestForgettingAnotherCompany, TestLiveSocketForTheWeb, TestMoneyOfAnotherCompany, TestMovesOfAnotherCompany, TestReferencesCarryTheTenant, TestReportsOfAnotherCompany, TestShipmentsOfAnotherCompany, TestTicketsOfAnotherCompany, TestTwoInstances, TestVehicleOutOfService, TestVehiclesAPI |  |  |
| FR-006 Shipment Creation | TestAmharicNamesFit, TestBookingAPI, TestCargoPieces, TestConsignee, TestDeliveryLifecycle, TestPlannedPickup | TestDelivery |  |
| FR-007 Shipment Assignment | TestAssignManyAPI, TestDeliveryLifecycle, TestLoadLimitUnderALock, TestPushes, TestVehicleOnOneTripWithinCapacity | TestDelivery |  |
| FR-008 Shipment Status Updates | TestDeliveryLifecycle, TestShipmentMovesAPI |  |  |
| FR-009 Shipment Search & Filtering | TestPhoneHealth, TestSavedViewsAPI, TestSearchByPhoneInAnyForm, TestShipmentBoardAPI, TestShipmentSearch, TestSyncNamesTheTruck |  |  |
| FR-010 Shipment Details View | TestDocumentsExportedAndRemoved, TestPageOfAnotherCompany, TestPapersOfAnotherCompany, TestShipmentFilesAPI, TestShipmentPageAPI |  |  |
| FR-011 Shipment Editing | TestBookingAPI, TestNewDestinationTextsTheDriver, TestPushes |  |  |
| FR-012 Shipment Cancellation | TestCancelReasonsFollowTheRoad, TestPushes, TestReopenFollowsTheRules |  |  |
| FR-013 Bulk Shipment Operations (in part not built: Appendix D) | TestImportAPI, TestImportShipments |  |  |
| FR-014 Offline Data Storage |  | TestDriverApp, TestDriverAppInABrowser |  |
| FR-015 Connectivity Detection & Handling |  | TestDriverAppInABrowser |  |
| FR-016 Shipment List View (Driver) |  | TestDriverAppInABrowser |  |
| FR-017 Shipment Detail View (Driver) | TestDriverConfig | TestDriverAppInABrowser |  |
| FR-018 Status Update (Driver) | TestDeliveredStraightFromAssigned, TestDeliveryLifecycle, TestRepeatDelayIsRecorded | TestDelivery, TestDriverAppInABrowser |  |
| FR-019 GPS Tracking | TestHeadingAwayFromTheDestination, TestPositionsKeptAfterReassignment, TestPositionsSentAgain, TestSmallerPositionsKeepsTheRows, TestTrackingPartitions |  |  |
| FR-020 Proof of Delivery - Signature | TestDeliveredStraightFromAssigned, TestDeliveriesStoredInS3, TestDeliveryLifecycle, TestDeliveryMediaRecorded, TestDeliveryWithUnreadablePhoneKept, TestHeldPODAfterReassignment, TestProofsOfAnotherCompany, TestRecentRecipientsAreSuggested | TestDelivery |  |
| FR-021 Proof of Delivery - Photo | TestDeliveriesStoredInS3, TestDeliveryByPresignedFiles, TestDeliveryByUploadedFiles, TestDeliveryMediaRecorded, TestHugePhotoRefused, TestPresignedURLs, TestPresignedUploads, TestRefusedPODLeavesNoFiles, TestUploadsOfAnotherCompany, TestUploadsThroughTheAPI | TestDelivery |  |
| FR-022 Delivery Location Verification | TestDeliveryAwayFromTheDestination |  |  |
| FR-023 Delivery Notes | TestDeliveryNotes |  |  |
| FR-024 SMS Fallback for Status Updates | TestCodesDontWait, TestDriverSMSCommands, TestEveryMoveTexted, TestInboundSMSOnceAndRepliesLimited, TestTextOvertakesAnUnsentMove, TestTextedMovesAreNotConflicts, TestTextedStartKeepsTheArrival, TestTextsThroughTheGateway |  |  |
| FR-025 Offline Map Support (in part not built: Appendix D) | TestPositionsInBatches |  |  |
| FR-026 App Settings | TestDriverSettingsFollowTheDriver, TestLivePositions, TestPositionsInBatches |  |  |
| FR-027 Dashboard Overview | TestLiveFromTheStart, TestLivePositions, TestLiveSocketForTheWeb, TestLiveUpdatesByRole, TestOverviewAPI, TestTwoInstances |  |  |
| FR-028 Live Map View | TestFleetMapAPI, TestFleetMapKeepsTheNewestPosition, TestPositionsOfAnotherCompany |  |  |
| FR-029 Shipment List View (Dispatcher) | TestShipmentBoardAPI |  |  |
| FR-030 Shipment Detail View (Dispatcher) | TestALongTripEndsWhereTheTruckIs, TestPositionsOfAnotherCompany, TestSMSLogAPI, TestShipmentMovesAPI, TestShipmentPageAPI |  |  |
| FR-031 Driver Management | TestAmharicNamesFit, TestDeactivatedDriverIsSignedOut, TestDriverLicence, TestPhoneTakenElsewhereIsExplained, TestRosterAPI, TestVehiclesAPI, TestWholeSpreadsheet |  |  |
| FR-032 Vehicle Management | TestVehicleOnOneTripWithinCapacity, TestVehiclePapers |  |  |
| FR-033 Notifications & Alerts | TestAlertBadgeIsPerPerson, TestAlertEmails, TestAlertRules, TestAlertsAPI, TestAlertsFromTheRoad, TestAlertsOfAnotherCompany, TestCopiesOfAnAlert, TestDeliveredAlertCanBeTurnedOff, TestDismissedAlertsStayDismissed, TestHeadingAwayFromTheDestination, TestLongStop, TestPhoneHealth, TestPlannedPickup, TestRepeatDelayIsRecorded, TestResolveAndRecipients |  |  |
| FR-034 Reports & Analytics | TestCancelReasonsFollowTheRoad, TestDriversDayBeginsAtTheirMidnight, TestReportsAPI, TestReportsOfAnotherCompany |  |  |
| FR-035 Dispatcher Messaging | TestAlertsFromTheRoad, TestBroadcastsAPI, TestBroadcastsOfAnotherCompany, TestDriverMessagesAreTheOffice, TestFeedBroadcasts, TestManyMessagesArriveInPages, TestOfficeMessageFallsBackToSMS, TestPushes, TestShipmentMovesAPI, TestUnstorableNote |  |  |
| FR-036 Shipment Tracking (Customer) | TestCodeLimitsLookTheSame, TestCodeTriesCannotRace, TestCustomersInAmharic, TestDeliveryLifecycle, TestTrackByPhoneAPI, TestTrackingAPI | TestDelivery |  |
| FR-037 SMS Notifications (Customer) | TestConsignee, TestCustomersInAmharic, TestCustomersInEnglishByDefault, TestDeliveryReportBeforeTheTextIsSaved, TestDeliveryReportWhileTheTextIsSaved, TestGatewayFaults, TestOptingOutOfTexts, TestSMSTexts, TestSettingsAPI, TestSettingsOfAnotherCompany, TestTextsOfAnotherCompany, TestTextsThroughTheGateway | TestDelivery |  |
| FR-038 Delivery Confirmation (Customer) | TestAnswersOfAnotherCompany, TestConfirmDeliveryAPI, TestDeliveryLifecycle | TestDelivery |  |
| FR-039 Automatic Sync Protocol | TestDriverConfig, TestFeedBroadcasts, TestFeedDeliversLateCommits, TestFeedFullDownloads, TestFeedPageOfExactlyTheLimit, TestFeedRemovesWithReasons, TestManyMessagesArriveInPages, TestPhonesOfAnotherCompany, TestPositionsSentAgain, TestSlowPhoneClock, TestSyncRefusals, TestSyncReplayIsIdempotent |  |  |
| FR-040 Conflict Resolution | TestEveryMoveTexted, TestHeldDeliveryAPI, TestHeldPODAfterReassignment, TestHeldPODOnCancelledShipment, TestOfficeDecisionWinsOverStaleDriverUpdate, TestOfficeStillWinsOverATextedMove, TestResentSyncIsNotAConflict, TestSyncRefusals, TestTextOvertakesAnUnsentMove, TestTextedMovesAreNotConflicts, TestTextedStartKeepsTheArrival, TestVersionsRaisedByEdits |  |  |
| FR-041 Data Retention | TestDocumentsExportedAndRemoved, TestExportAPI, TestExportHoldsEverything, TestExportOfAnotherCompany, TestForgettingAnotherCompany, TestRemovePersonDetails, TestRetentionClearsAccountLinks, TestRetentionRemovesOldCustomerDetails |  |  |
| FR-042 Audit Logging | TestAuditAPI, TestAuditOfAnotherCompany, TestHistoryIsAppendOnly, TestPlatformAuditAPI |  |  |
| FR-043 Subscription Plans | TestBillingAPI, TestCancelSubscription, TestCancelWithRenewalUnpaid, TestDowngradeWaitsForTheEndOfThePeriod, TestEnterpriseTerms, TestPayingForAPlan, TestPlansAPI, TestTrialEndMakesTheAccountReadOnly, TestTrialNotices, TestUpgradeIsProrated |  |  |
| FR-044 Billing Management | TestBillingAPI, TestCancelWithRenewalUnpaid, TestCountedForEachCompany, TestMe, TestMoneyOfAnotherCompany, TestPayingByReference, TestPayingByReferenceThroughCBEBirr, TestPayingForAPlan, TestPayingThroughTelebirr, TestPaymentForAPaidInvoiceIsRefunded, TestPlanChangesAPI, TestPlatformBillingAPI, TestRenewalAfterSuspension, TestRenewalKeepsTheBillingDay, TestRenewalOverdueAndBankTransfer, TestSignupWithAPaidPlan, TestTelebirrNotificationFaults, TestTextOverageIsInvoiced, TestUpgradeIsProrated | TestPayingWithCBEBirr, TestPayingWithTelebirr |  |
| FR-045 Usage Tracking | TestTextOverageIsInvoiced, TestTrialTextsStopAtTheAllowance, TestUsageAlerts |  |  |
| FR-046 Public API (in part not built: Appendix D) | TestAPIKeysAPI, TestAPIKeysAreTheAdminsAlone, TestCreateWithIdempotencyKey, TestDepartureVersion, TestIdempotencyKeys, TestKeysOfAnotherCompany, TestPublicAPI, TestShipmentCodesAndActions, TestShipmentVersions, TestSpecificationMatchesTheAPI |  |  |
| FR-047 Webhooks (in part not built: Appendix D) | TestWebhookAnswersThatArentText, TestWebhookWorkerDies, TestWebhooks, TestWebhooksAPI, TestWebhooksOfAnotherCompany, TestWebhooksStayOnTheInternet |  |  |
| FR-048 Company Onboarding | TestOverviewAPI, TestSignupAPI, TestSignupWithAPaidPlan |  |  |
| FR-049 Platform Admin Dashboard | TestDeleteCompany, TestPlatformAuditAPI, TestPlatformBillingAPI, TestPlatformCompaniesAPI, TestPlatformHealthAPI, TestPlatformTicketsAPI, TestTicketsAPI, TestTicketsOfAnotherCompany |  |  |

## Requirements no test names

None.

## Tests of operations

| Test | Suite |
|:--|:--|
| TestAWorkerKilled | end to end |
| TestAppVersions | integration |
| TestBackupAndRestore | end to end |
| TestBrokerErrors | integration |
| TestBrokerRetries | integration |
| TestDeployLeavesNoGap | end to end |
| TestDirectAddressIsPostgres | integration |
| TestDriverDiagnostics | integration |
| TestDriverMapStyles | integration |
| TestEdge | end to end |
| TestFilesBackup | integration |
| TestGarageSetup | integration |
| TestLiveSubscriptions | integration |
| TestManyClientsShareFewConnections | integration |
| TestMap | end to end |
| TestMetrics | integration |
| TestMigrations | integration |
| TestMonitoring | end to end |
| TestNoCopyToRead | integration |
| TestOneSchedulerLeadsBehindPgBouncer | integration |
| TestParity | unit |
| TestParkedMessages | integration |
| TestPointInTimeRestore | end to end |
| TestProvidersWithOtherSettings | integration |
| TestPushTokens | integration |
| TestPushesThroughExpo | integration |
| TestRabbitMQ | integration |
| TestRetentionGoesOn | integration |
| TestS3Storage | integration |
| TestScheduledJobs | integration |
| TestSeparateProcesses | integration |
| TestSharedRateLimits | integration |
| TestStoppingWhileSending | integration |
| TestTraces | end to end |
| TestUnstorableText | integration |
| TestWithoutRabbitMQ | end to end |
| TestWithoutRedis | end to end |
