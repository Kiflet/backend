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
| FR-001 User Registration | TestAccountAPI, TestChangedEmailNeedsConfirming, TestCodesDontWait, TestFailedSignupKeepsItsCode, TestSignupAPI, TestSignupConfirmsPhoneAndEmail |  |  |
| FR-002 User Authentication | TestAccountAPI, TestCodeBudget, TestDriverPINReset, TestDriversBehindOneAddress, TestExpiredCodesAreNotSent, TestLockoutStartsAgainAfterExpiry, TestPasswordReset, TestPasswordResetAPI, TestRateLimits, TestSessionAPI, TestStaffResetByPhone, TestUnconfirmedStaffEmailGetsNoReset, TestWrongAppNeedsTheRightCredential | TestDriverAppInABrowser |  |
| FR-003 Session Management | TestAccountAPI, TestDeactivatedDriverIsSignedOut, TestLiveFeedSessionCheck, TestMe, TestPasswordReset, TestPasswordResetAPI, TestSessionAPI |  |  |
| FR-004 Role-Based Access Control | TestAPIKeysAreTheAdminsAlone, TestDriversAPI, TestLiveUpdatesByRole, TestStaffRoles, TestTeamAPI, TestTeamPage |  |  |
| FR-005 Multi-Tenant Isolation | TestAForgottenCompany, TestAnotherCompanysRowsAreRefused, TestBackgroundWorkIsWalledOff, TestCompaniesAreIsolated, TestEveryTableIsWalledOff, TestLiveSocketForTheWeb, TestReferencesCarryTheTenant, TestTwoInstances, TestVehiclesAPI |  |  |
| FR-006 Shipment Creation | TestAmharicNamesFit, TestBookingAPI, TestBookingEstimate, TestCargoPieces, TestCargoValueInSantim, TestConsignee, TestDeliveryLifecycle, TestPlannedPickup, TestShipmentCharges | TestDelivery |  |
| FR-007 Shipment Assignment | TestAssignManyAPI, TestBulkAssign, TestDeliveryLifecycle, TestLoadLimitUnderALock, TestPushes, TestVehicleOnOneTripWithinCapacity | TestDelivery |  |
| FR-008 Shipment Status Updates | TestDeliveryLifecycle, TestShipmentMovesAPI |  |  |
| FR-009 Shipment Search & Filtering | TestPhoneHealth, TestSavedViews, TestSavedViewsAPI, TestSearchByPhoneInAnyForm, TestShipmentBoardAPI, TestShipmentSearch, TestSyncNamesTheTruck |  |  |
| FR-010 Shipment Details View | TestShipmentDocuments, TestShipmentFilesAPI, TestShipmentPageAPI |  |  |
| FR-011 Shipment Editing | TestBookingAPI, TestNewDestinationTextsTheDriver, TestPushes |  |  |
| FR-012 Shipment Cancellation | TestCancelReasonsFollowTheRoad, TestPushes, TestReopenFollowsTheRules |  |  |
| FR-013 Bulk Shipment Operations (in part not built: Appendix D) | TestBulkAssign, TestImportAPI, TestImportShipments |  |  |
| FR-014 Offline Data Storage |  | TestDriverApp, TestDriverAppInABrowser |  |
| FR-015 Connectivity Detection & Handling |  | TestDriverAppInABrowser |  |
| FR-016 Shipment List View (Driver) |  | TestDriverAppInABrowser |  |
| FR-017 Shipment Detail View (Driver) | TestDriverConfig | TestDriverAppInABrowser |  |
| FR-018 Status Update (Driver) | TestDeliveredStraightFromAssigned, TestDeliveryLifecycle, TestRepeatDelayIsRecorded | TestDelivery, TestDriverAppInABrowser |  |
| FR-019 GPS Tracking | TestHeadingAwayFromTheDestination, TestPositionsKeptAfterReassignment, TestPositionsSentAgain, TestSmallerPositionsKeepsTheRows, TestTrackingPartitions |  |  |
| FR-020 Proof of Delivery - Signature | TestDeliveredStraightFromAssigned, TestDeliveriesStoredInS3, TestDeliveryLifecycle, TestDeliveryMediaRecorded, TestDeliveryWithUnreadablePhoneKept, TestHeldPODAfterReassignment, TestRecentRecipientsAreSuggested | TestDelivery |  |
| FR-021 Proof of Delivery - Photo | TestDeliveriesStoredInS3, TestDeliveryByPresignedFiles, TestDeliveryByUploadedFiles, TestDeliveryMediaRecorded, TestHugePhotoRefused, TestPresignedURLs, TestPresignedUploads, TestRefusedPODLeavesNoFiles, TestUploadsThroughTheAPI | TestDelivery |  |
| FR-022 Delivery Location Verification | TestDeliveryAwayFromTheDestination |  |  |
| FR-023 Delivery Notes | TestDeliveryNotes |  |  |
| FR-024 SMS Fallback for Status Updates | TestCodesDontWait, TestDriverSMSCommands, TestEveryMoveTexted, TestInboundSMSOnceAndRepliesLimited, TestTextOvertakesAnUnsentMove, TestTextedMovesAreNotConflicts, TestTextedStartKeepsTheArrival, TestTextsThroughTheGateway |  |  |
| FR-025 Offline Map Support (in part not built: Appendix D) | TestPositionsInBatches |  |  |
| FR-026 App Settings | TestDriverSettingsFollowTheDriver, TestLivePositions, TestPositionsInBatches |  |  |
| FR-027 Dashboard Overview | TestLivePositions, TestLiveSocketForTheWeb, TestLiveUpdatesByRole, TestOverviewAPI, TestTwoInstances |  |  |
| FR-028 Live Map View | TestFleetMapAPI, TestFleetMapKeepsTheNewestPosition |  |  |
| FR-029 Shipment List View (Dispatcher) | TestSavedViews, TestShipmentBoardAPI |  |  |
| FR-030 Shipment Detail View (Dispatcher) | TestALongTripEndsWhereTheTruckIs, TestSMSLogAPI, TestShipmentMovesAPI, TestShipmentPageAPI |  |  |
| FR-031 Driver Management | TestAmharicNamesFit, TestDeactivatedDriverIsSignedOut, TestDriverLicence, TestPhoneTakenElsewhereIsExplained, TestRosterAPI, TestVehiclesAPI |  |  |
| FR-032 Vehicle Management | TestVehicleOnOneTripWithinCapacity, TestVehiclePapers |  |  |
| FR-033 Notifications & Alerts | TestAlertBadgeIsPerPerson, TestAlertEmails, TestAlertRules, TestAlertsAPI, TestAlertsFromTheRoad, TestDeliveredAlertCanBeTurnedOff, TestDismissedAlertsStayDismissed, TestHeadingAwayFromTheDestination, TestLongStop, TestPhoneHealth, TestPlannedPickup, TestRepeatDelayIsRecorded, TestResolveAndRecipients |  |  |
| FR-034 Reports & Analytics | TestCancelReasonsFollowTheRoad, TestReportFilters, TestReportsAPI |  |  |
| FR-035 Dispatcher Messaging | TestAlertsFromTheRoad, TestBroadcastsAPI, TestDriverMessagesAreTheOffice, TestFeedBroadcasts, TestManyMessagesArriveInPages, TestMessageEveryDriverOnTheRoad, TestOfficeMessageFallsBackToSMS, TestPushes, TestShipmentMovesAPI |  |  |
| FR-036 Shipment Tracking (Customer) | TestCodeLimitsLookTheSame, TestCodeTriesCannotRace, TestCustomersInAmharic, TestDeliveryLifecycle, TestPublicTrackingIsMinimal, TestTrackByPhoneAPI, TestTrackingAPI, TestTrackingPageDetails | TestDelivery |  |
| FR-037 SMS Notifications (Customer) | TestConsignee, TestCustomersInAmharic, TestCustomersInEnglishByDefault, TestDeliveryReportBeforeTheTextIsSaved, TestGatewayFaults, TestSMSTexts, TestSettingsAPI, TestTextsThroughTheGateway | TestDelivery |  |
| FR-038 Delivery Confirmation (Customer) | TestConfirmDeliveryAPI, TestDeliveryLifecycle | TestDelivery |  |
| FR-039 Automatic Sync Protocol | TestDriverConfig, TestFeedBroadcasts, TestFeedDeliversLateCommits, TestFeedFullDownloads, TestFeedPageOfExactlyTheLimit, TestFeedRemovesWithReasons, TestManyMessagesArriveInPages, TestPositionsSentAgain, TestSlowPhoneClock, TestSyncRefusals, TestSyncReplayIsIdempotent |  |  |
| FR-040 Conflict Resolution | TestEveryMoveTexted, TestHeldDeliveryAPI, TestHeldPODAfterReassignment, TestHeldPODOnCancelledShipment, TestOfficeDecisionWinsOverStaleDriverUpdate, TestOfficeStillWinsOverATextedMove, TestResentSyncIsNotAConflict, TestSyncRefusals, TestTextOvertakesAnUnsentMove, TestTextedMovesAreNotConflicts, TestTextedStartKeepsTheArrival, TestVersionsRaisedByEdits |  |  |
| FR-041 Data Retention | TestExportAPI, TestExportHoldsEverything, TestRemovePersonDetails, TestRetentionClearsAccountLinks, TestRetentionRemovesOldCustomerDetails |  |  |
| FR-042 Audit Logging | TestAuditAPI, TestHistoryIsAppendOnly, TestPlatformAuditAPI, TestPlatformAuditAndHealth |  |  |
| FR-043 Subscription Plans | TestBillingAPI, TestCancelSubscription, TestCancelWithRenewalUnpaid, TestDowngradeWaitsForTheEndOfThePeriod, TestEnterpriseTerms, TestPayingForAPlan, TestPlansAPI, TestTrialEndMakesTheAccountReadOnly, TestTrialNotices, TestUpgradeIsProrated |  |  |
| FR-044 Billing Management | TestBillingAPI, TestCancelWithRenewalUnpaid, TestMe, TestPayingByReference, TestPayingByReferenceThroughCBEBirr, TestPayingForAPlan, TestPayingThroughTelebirr, TestPaymentForAPaidInvoiceIsRefunded, TestPlanChangesAPI, TestPlatformBillingAPI, TestRenewalAfterSuspension, TestRenewalKeepsTheBillingDay, TestRenewalOverdueAndBankTransfer, TestSignupWithAPaidPlan, TestTelebirrNotificationFaults, TestTextOverageIsInvoiced, TestUpgradeIsProrated | TestPayingWithCBEBirr, TestPayingWithTelebirr |  |
| FR-045 Usage Tracking | TestTextOverageIsInvoiced, TestTrialTextsStopAtTheAllowance, TestUsageAlerts |  |  |
| FR-046 Public API (in part not built: Appendix D) | TestAPIKeysAPI, TestAPIKeysAreTheAdminsAlone, TestCreateWithIdempotencyKey, TestIdempotencyKeys, TestPublicAPI, TestShipmentCodesAndActions, TestShipmentVersions, TestSpecificationMatchesTheAPI |  |  |
| FR-047 Webhooks (in part not built: Appendix D) | TestWebhooks, TestWebhooksAPI, TestWebhooksStayOnTheInternet |  |  |
| FR-048 Company Onboarding | TestOverviewAPI, TestSignupAPI, TestSignupConfirmsPhoneAndEmail, TestSignupWithAPaidPlan |  |  |
| FR-049 Platform Admin Dashboard | TestDeleteCompany, TestPlatformAdminStaysOnPlatform, TestPlatformAuditAPI, TestPlatformAuditAndHealth, TestPlatformBillingAPI, TestPlatformCompaniesAPI, TestPlatformHealthAPI, TestPlatformTicketsAPI, TestSupportTickets, TestTicketsAPI |  |  |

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
| TestWithoutRabbitMQ | end to end |
| TestWithoutRedis | end to end |
