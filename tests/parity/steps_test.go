//go:build parity

package parity

// step is one thing someone does, sent to both apps. {name} in its path,
// its body and its headers is what an earlier step kept under that name,
// which each app has a value of its own for, or one of the days and moments that
// TestParity counts from now, so that what is to come stays so.
type step struct {
	by     string // who: the name they signed in under, or nobody
	do     string // the method and the path; /api/v1 goes before it unless it starts with /dev or /api
	body   string
	header map[string]string
	want   int // the old app's status: a step that stops working tests nothing
	// keep names values of the answer for later steps: "load=id".
	keep string
	// sql runs on both databases before the step; code and link read what
	// was sent to a phone or an email address, and keep it as {code} or
	// {link}.
	sql, code, link string
}

const (
	ok = 200

	booking = `{"origin":{"city":"Addis Ababa","address":"Kality, gate 3"},"destination":{"city":"Adama","address":"Franko area","lat":8.54,"lng":39.27},
		"customer":{"name":"Parity Traders","phone":"0921000001"},"receiver":{"name":"Parity Stores","phone":"0921000002"},
		"cargo":{"description":"Cement","weight_kg":10000.5,"value_santim":18000000,"pieces":200,"unit":"bags"},"instructions":"Call ahead","priority":"high"`
	importFile = "origin_city,origin_address,destination_city,destination_address,customer_name,customer_phone,cargo_description,cargo_weight\n" +
		"Addis Ababa,Merkato,Hawassa,Piassa,Imported Traders,0921000003,Coffee,7200\n"
	pdf = "%PDF-1.4\n1 0 obj<</Type/Catalog>>endobj\ntrailer<</Root 1 0 R>>\n%%EOF\n"
	png = "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89" +
		"\x00\x00\x00\nIDATx\x9cc\x00\x01\x00\x00\x05\x00\x01\r\n-\xb4\x00\x00\x00\x00IEND\xaeB`\x82"
)

// steps is a working day that uses every operation that changes something,
// at least once each with success (TestParity checks), on the demo company
// and on others that sign up for it.
var steps = []step{
	// Signing in, and a second session to end.
	{by: "admin", do: "POST /session", body: `{"identifier":"demo@kiflet.et","password":"kiflet-demo"}`, want: 201},
	{by: "platform", do: "POST /session", body: `{"identifier":"admin@kiflet.et","password":"kiflet-admin","remember":true}`, want: 201},
	{by: "dispatcher", do: "POST /session", body: `{"identifier":"0911000003","password":"kiflet-demo"}`, want: 201},
	{by: "elsewhere", do: "POST /session", body: `{"identifier":"demo@kiflet.et","password":"kiflet-demo"}`, want: 201},
	{by: "elsewhere", do: "POST /session", body: `{"identifier":"demo@kiflet.et","password":"wrong"}`, want: 401},
	{by: "leaving", do: "POST /session", body: `{"identifier":"dispatch@kiflet.et","password":"kiflet-demo"}`, want: 201},
	{by: "leaving", do: "DELETE /session", want: ok},
	{by: "admin", do: "GET /me/sessions", want: ok, keep: "session=sessions.0.id"},
	{by: "admin", do: "POST /me/sessions/{session}/revoke", want: ok},
	{by: "elsewhere", do: "POST /session", body: `{"identifier":"demo@kiflet.et","password":"kiflet-demo"}`, want: 201},
	{by: "admin", do: "POST /me/sessions/revoke-others", want: ok},

	// Another company signs up, and confirms its address.
	{by: "rival", do: "POST /signup", body: `{"company":"Rival Freight","city":"Hawassa","full_name":"Rahel Mekonnen","email":"rahel@rival.example","phone":"0920000001","password":"correct-horse-1","plan":"starter","cycle":"annual"}`, want: 201},
	{by: "rival", do: "GET /signup", want: ok},
	{by: "rival", sql: `UPDATE verification_codes SET created_at = created_at - interval '5 minutes'`, do: "POST /signup/resend", want: ok},
	{by: "rival", do: "POST /signup/verify", body: `{"code":"000000"}`, want: 400},
	{by: "rival", code: "0920000001", do: "POST /signup/verify", body: `{"code":"{code}"}`, want: 201},
	{by: "rival", do: "POST /me/verify-email", want: ok},
	{link: "rahel@rival.example", do: "POST /email/verify/{link}", want: ok},

	// The fleet.
	{by: "admin", do: "POST /vehicles", body: `{"plate":"3-A54321 AA","type":"medium_truck","capacity_kg":5000,"insurance_expires_on":"{in_two_weeks}","inspection_due_on":"{in_half_a_year}"}`, want: 201, keep: "truck=id"},
	{by: "admin", do: "PATCH /vehicles/{truck}", body: `{"capacity_kg":5500,"inspection_due_on":null}`, header: map[string]string{"If-Match": `"1"`}, want: ok},
	{by: "admin", do: "PATCH /vehicles/{truck}", body: `{"capacity_kg":6000}`, header: map[string]string{"If-Match": `"1"`}, want: 412},
	{by: "admin", do: "POST /vehicles", body: `{"plate":"3-A54321 AA"}`, want: 400},
	{by: "admin", do: "POST /drivers", body: `{"full_name":"Parity Driver","phone":"0920000011","vehicle_id":"{truck}","licence_expires_on":"{in_a_week}"}`, want: 201, keep: "driver=id pin=credential.value"},
	{by: "admin", do: "POST /drivers", body: `{"full_name":"Second Driver","phone":"0920000012"}`, want: 201, keep: "second=id second_pin=credential.value"},
	{by: "admin", do: "POST /drivers", body: `{"full_name":"Third Driver","phone":"0920000013"}`, want: 201, keep: "third=id"},
	{by: "admin", do: "PATCH /drivers/{second}", body: `{"full_name":"Second Driver Renamed","licence_expires_on":"{in_ten_days}"}`, want: ok},
	{by: "admin", do: "POST /drivers/{driver}/licence-reminder", want: ok},
	{by: "admin", do: "POST /drivers/{third}/reset", want: ok},
	{by: "admin", do: "POST /drivers/{third}/active", body: `{"active":false}`, want: ok},
	{by: "admin", do: "POST /drivers/{third}/anonymise", want: ok},

	// The team, and a manager who chooses a password.
	{by: "admin", do: "POST /team", body: `{"full_name":"Fleet Manager","email":"fleet@parity.example","phone":"0920000021","role":"fleet_manager"}`, want: 201, keep: "manager_id=id password=credential.value"},
	{by: "manager", do: "POST /session", body: `{"identifier":"fleet@parity.example","password":"{password}"}`, want: 201},
	{by: "manager", do: "GET /vehicles", want: 403},
	{by: "manager", do: "POST /me/password", body: `{"new_password":"correct-horse-2"}`, want: ok},
	{by: "manager", do: "PATCH /me", body: `{"full_name":"Fleet Manager Renamed"}`, want: ok},
	{by: "admin", do: "POST /team", body: `{"full_name":"Short Stay","email":"short@parity.example","role":"dispatcher"}`, want: 201, keep: "short=id"},
	{by: "admin", do: "PATCH /team/{short}", body: `{"role":"fleet_manager","phone":"0920000022"}`, want: ok},
	{by: "admin", do: "POST /team/{short}/reset", want: ok},
	{by: "admin", do: "POST /team/{short}/active", body: `{"active":false}`, want: ok},
	{by: "admin", do: "POST /team/{short}/anonymise", want: ok},

	// The settings.
	{by: "admin", do: "PATCH /settings", body: `{"tin":"0012345678","contact_phone":"0911223344","contact_email":"office@parity.example","sms_on_created":true,"sms_on_dispatched":true,"customer_language":"am","max_active_per_driver":5,"alert_on_delivery":true}`, want: ok},
	{by: "admin", do: "PUT /alert-rules", body: `{"problems_on":true,"late_on":true,"late_minutes":45,"offline_on":true,"offline_minutes":30,"stop_on":true,"stop_minutes":60,"route_on":true,"route_km":15}`, want: ok},
	{by: "admin", do: "PUT /alert-recipients", body: `{"people":[{"id":"{manager_id}","emails":"all","texts":"problems"}]}`, want: ok},
	{by: "admin", do: "PUT /me/alert-emails", body: `{"codes":["driver_offline","issue_reported"]}`, want: ok},
	{by: "admin", do: "POST /api-keys", body: `{"name":"Parity"}`, want: 201, keep: "key=secret"},
	{by: "admin", do: "POST /api-keys", body: `{"name":"Short stay"}`, want: 201, keep: "short_key=api_key.id"},
	{by: "admin", do: "POST /api-keys/{short_key}/revoke", want: ok},
	{by: "admin", do: "POST /webhooks", body: `{"url":"http://127.0.0.1:9/hooks","events":["shipment.created","shipment.status_changed","shipment.delivered","shipment.issue_reported"]}`, want: 201, keep: "webhook=id"},
	{by: "admin", do: "POST /webhooks", body: `{"url":"http://127.0.0.1:9/short","events":["shipment.created"]}`, want: 201, keep: "short_hook=id"},
	{by: "admin", do: "PATCH /webhooks/{short_hook}", body: `{"events":["shipment.delivered"]}`, want: ok},
	{by: "admin", do: "POST /webhooks/{short_hook}/pause", want: ok},
	{by: "admin", do: "POST /webhooks/{short_hook}/resume", want: ok},
	{by: "admin", do: "POST /webhooks/{short_hook}/secret", want: ok},
	{by: "admin", do: "DELETE /webhooks/{short_hook}", want: ok},
	{by: "admin", do: "POST /webhooks/{webhook}/test", want: ok},

	// Booking: by the office, by a program (and again, with its key), and
	// from a file.
	{by: "dispatcher", do: "POST /shipments", body: booking + `,"driver_id":"{driver}","planned_pickup":"{tomorrow}T06:00:00Z","estimated_delivery":"{tomorrow}T14:00:00Z"}`, want: 201, keep: "load=id tracking=tracking_number"},
	{by: "key", do: "POST /shipments", body: booking + `}`, header: map[string]string{"Idempotency-Key": "parity-1"}, want: 201, keep: "keyed=id"},
	{by: "key", do: "POST /shipments", body: booking + `}`, header: map[string]string{"Idempotency-Key": "parity-1"}, want: 201},
	{by: "key", do: "POST /shipments", body: booking + `,"driver_id":"{driver}"}`, header: map[string]string{"Idempotency-Key": "parity-1"}, want: 422},
	{by: "key", do: "PATCH /shipments/{keyed}", body: `{"instructions":"Gate 4","cargo":{"description":"Steel","weight_kg":800}}`, header: map[string]string{"If-Match": `"1"`}, want: ok},
	{by: "key", do: "PATCH /shipments/{keyed}", body: `{"instructions":"Gate 5"}`, header: map[string]string{"If-Match": `"1"`}, want: 412},
	{by: "key", do: "POST /shipments/{keyed}/assign", body: `{"driver_id":"{second}","vehicle_id":"{truck}"}`, want: ok},
	{by: "key", do: "POST /shipments/{keyed}/cancel", body: `{"reason":"customer_request","note":"Called"}`, want: ok},
	{by: "dispatcher", do: "POST /shipments/{keyed}/reopen", want: ok},
	{by: "dispatcher", do: "POST /shipments/import", body: importFile, header: map[string]string{"Content-Type": "text/csv"}, want: ok},
	{by: "dispatcher", do: "POST /shipments/import/confirm", body: importFile, header: map[string]string{"Content-Type": "text/csv"}, want: 201, keep: "imported=shipments.0.id"},
	{by: "dispatcher", do: "POST /shipments/assign", body: `{"shipment_ids":["{imported}","{keyed}"],"driver_id":"{second}"}`, want: ok},
	{by: "dispatcher", do: "POST /shipments/{load}/notes", body: `{"text":"Bring the papers","to":"driver","sms":true}`, want: 201},
	{by: "dispatcher", do: "POST /shipments/{load}/notes", body: `{"text":"Paid in cash","to":"office"}`, want: 201},
	{by: "dispatcher", do: "POST /shipments/{load}/charges", body: `{"description":"Freight","amount_santim":900000}`, want: 201, keep: "charge=charges.0.id"},
	{by: "dispatcher", do: "POST /shipments/{keyed}/charges", body: `{"description":"Loading","amount_santim":50000}`, want: 201},
	{by: "dispatcher", do: "DELETE /shipments/{load}/charges/{charge}", want: ok},
	{by: "dispatcher", do: "POST /shipments/{load}/documents?kind=customs&name=Customs.pdf", body: pdf, header: map[string]string{"Content-Type": "application/pdf"}, want: 201, keep: "document=id"},
	{by: "dispatcher", do: "POST /shipments/{keyed}/documents?kind=other", body: png, header: map[string]string{"Content-Type": "image/png"}, want: 201},
	{by: "dispatcher", do: "DELETE /shipments/{load}/documents/{document}", want: ok},
	{by: "dispatcher", do: "POST /views", body: `{"name":"Late ones","query":"tab=late&sort=eta_asc"}`, want: 201, keep: "view=id"},
	{by: "dispatcher", do: "POST /views", body: `{"name":"Kept","query":"priority=urgent"}`, want: 201},
	{by: "dispatcher", do: "DELETE /views/{view}", want: ok},
	{by: "dispatcher", do: "POST /broadcasts", body: `{"body":"The Adama road is closed until noon."}`, want: 201},

	// The driver: signing in, their PIN, and a day on the road.
	{do: "POST /driver/login", body: `{"phone":"0920000011","pin":"{pin}","device_id":"parity-phone"}`, want: ok, keep: "driver_token=token"},
	{by: "driver", do: "POST /driver/pin", body: `{"current_pin":"{pin}","new_pin":"4826"}`, want: ok},
	{by: "driver", do: "POST /driver/push-token", body: `{"token":"ExponentPushToken[parity]","platform":"android","device_id":"parity-phone"}`, want: ok},
	{by: "driver", do: "POST /driver/diagnostics", body: `{"device_id":"parity-phone","device":{"model":"Tecno Spark","os_version":"13","location":"always","precise":true,"notifications":true,"battery_exempt":false,"positions_waiting":3},"log":[{"at":"{now}","kind":"sync","detail":"no signal"}]}`, want: 201},
	{by: "driver", do: "POST /driver/sync", body: `{"device_id":"parity-phone","app_version":"1.0.0","device_time":"{now}","battery":81,"pending":2,"storage_kb":120000,"tracking_paused":false,"power_saving":false,
		"device":{"model":"Tecno Spark","os_version":"13","location":"always","precise":true},"settings":{"language":"am","battery_saver":true,"vibrate":false},
		"statuses":[{"client_id":"s-1","shipment_id":"{load}","status":"in_transit","lat":9.0,"lng":38.7,"recorded_at":"{now}"},{"client_id":"s-2","shipment_id":"{load}","status":"flying","recorded_at":"{now}"}],
		"locations":[{"client_id":"l-1","shipment_id":"{load}","lat":9.01,"lng":38.76,"accuracy":12.5,"speed":11,"heading":90,"battery":80,"recorded_at":"{now}"},{"client_id":"l-2","shipment_id":"{load}","lat":200,"lng":38.7,"recorded_at":"{now}"}],
		"messages":[{"client_id":"m-1","shipment_id":"{load}","text":"Leaving the depot","recorded_at":"{now}"}]}`, want: ok, keep: "cursor=cursor"},
	{by: "driver", do: "POST /driver/sync", body: `{"device_id":"parity-phone","since":"{cursor}","statuses":[{"client_id":"s-1","shipment_id":"{load}","status":"in_transit","recorded_at":"{now}"},{"client_id":"s-3","shipment_id":"{load}","status":"delayed","reason":"road_conditions","note":"Rain"}]}`, want: ok},
	{by: "driver", do: "POST /driver/uploads", body: `{"files":[{"kind":"signature","size":{png_size},"md5":"{png_md5}"}]}`, want: ok, keep: "upload=uploads.0.url upload_key=uploads.0.key"},
	{do: "PUT {upload}", body: png, header: map[string]string{"Content-Type": "image/png", "Content-MD5": "{png_md5_64}"}, want: 204},
	{by: "driver", do: "POST /driver/sync", body: `{"device_id":"parity-phone","statuses":[{"client_id":"s-4","shipment_id":"{load}","status":"arrived"}],
		"pods":[{"client_id":"p-1","shipment_id":"{load}","recipient_name":"Meseret Tadesse","recipient_phone":"0921000002","signature_file":{"key":"{upload_key}"},"notes":"Two bags torn","lat":8.60,"lng":39.40,"location_reason":"gps_inaccurate","recorded_at":"{now}"}]}`, want: ok},

	// The customer: following the load, and saying it arrived.
	{by: "customer", do: "POST /track/phone", body: `{"phone":"0921000001"}`, want: ok},
	{by: "customer", code: "0921000001", do: "POST /track/phone/verify?lang=am", body: `{"phone":"0921000001","code":"{code}"}`, want: ok},
	{link: "0921000002", do: "POST /confirm/{link}", body: `{"answer":"problem","note":"Two bags torn"}`, want: ok},

	// A delivery recorded after the load was given to someone else waits
	// for the office, which accepts one and dismisses another.
	{by: "dispatcher", do: "POST /shipments", body: booking + `,"driver_id":"{driver}"}`, want: 201, keep: "handed=id"},
	{by: "dispatcher", do: "POST /shipments", body: booking + `,"driver_id":"{driver}"}`, want: 201, keep: "handed_too=id"},
	{by: "driver", do: "POST /driver/sync", body: `{"device_id":"parity-phone","statuses":[{"client_id":"s-5","shipment_id":"{handed}","status":"in_transit"},{"client_id":"s-6","shipment_id":"{handed_too}","status":"in_transit"}]}`, want: ok},
	{by: "dispatcher", do: "POST /shipments/{handed}/assign", body: `{"driver_id":"{second}"}`, want: ok},
	{by: "dispatcher", do: "POST /shipments/{handed_too}/assign", body: `{"driver_id":"{second}"}`, want: ok},
	{by: "driver", do: "POST /driver/sync", body: `{"device_id":"parity-phone","pods":[{"client_id":"p-2","shipment_id":"{handed}","recipient_name":"Almaz Desta","signature":"data:image/png;base64,{png}","recorded_at":"{earlier}"},{"client_id":"p-3","shipment_id":"{handed_too}","recipient_name":"Kebede Alemu","signature":"data:image/png;base64,{png}","recorded_at":"{before}"}]}`, want: ok},
	{by: "dispatcher", do: "GET /shipments/{handed}/overview", want: ok, keep: "pod=to_review.0.id"},
	{by: "dispatcher", do: "GET /shipments/{handed_too}/overview", want: ok, keep: "pod_too=to_review.0.id"},
	{by: "dispatcher", do: "POST /shipments/{handed}/pods/{pod}/accept", want: ok},
	{by: "dispatcher", do: "POST /shipments/{handed_too}/pods/{pod_too}/dismiss", want: ok},
	{by: "dispatcher", do: "POST /shipments/{imported}/status", body: `{"status":"in_transit"}`, want: ok},
	{by: "dispatcher", do: "POST /shipments/{imported}/status", body: `{"status":"issue","reason":"breakdown","note":"At Mojo"}`, want: ok},
	{by: "dispatcher", do: "POST /shipments/{imported}/status", body: `{"status":"delivered"}`, want: ok},

	// What the webhook was sent, and one of them again.
	{by: "admin", sql: `UPDATE webhook_deliveries SET status = 'failed'`, do: "GET /webhooks/{webhook}/deliveries", want: ok, keep: "delivery=deliveries.0.id"},
	{by: "admin", do: "POST /webhooks/{webhook}/deliveries/{delivery}/resend", want: ok},

	// Texts: from the simulator, and through the gateway.
	{by: "admin", do: "POST /sms/simulate", body: `{"from":"0921000001","body":"HELP"}`, want: ok},
	{do: "POST /api/callbacks/sms/inbound", body: `{"message_id":"G-1","from":"0920000012","message":"HELP"}`, header: map[string]string{"X-Webhook-Secret": "inbound-secret"}, want: ok},
	{do: "POST /api/callbacks/sms/inbound", body: `{"message_id":"G-1","from":"0920000012","message":"HELP"}`, header: map[string]string{"X-Webhook-Secret": "inbound-secret"}, want: ok},
	{do: "POST /api/callbacks/sms/inbound", body: `{"from":"0920000012","message":"HELP"}`, want: 401},
	{do: "POST /api/callbacks/sms/status", body: `{"message_id":"unknown","status":"delivered"}`, header: map[string]string{"X-Webhook-Secret": "inbound-secret"}, want: ok},

	// The alerts it all raised.
	{by: "dispatcher", do: "GET /alerts", want: ok, keep: "alert=alerts.0.id"},
	{by: "dispatcher", do: "POST /alerts/read", want: ok},
	{by: "dispatcher", do: "POST /alerts/{alert}/resolve", body: `{"note":"Seen to"}`, want: ok},

	// Billing: a plan, paid at the stand-in checkout, by the bank, and by
	// CBE Birr's reference; one invoice cancelled, one payment refunded.
	{by: "rival", do: "POST /billing/plan", body: `{"plan":"starter","cycle":"monthly"}`, want: ok, keep: "invoice=invoice.id"},
	{by: "rival", do: "POST /invoices/{invoice}/pay", body: `{"provider":"telebirr"}`, want: 201, keep: "payment=payment_id checkout=checkout_url"},
	{do: "POST {checkout}", body: "answer=approve", header: map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, want: 303},
	{by: "rival", do: "GET /payments/{payment}", want: ok},
	{by: "rival", do: "POST /billing/plan", body: `{"plan":"business","cycle":"monthly"}`, want: ok, keep: "upgrade=invoice.id"},
	{by: "rival", do: "POST /invoices/{upgrade}/pay", body: `{"provider":"telebirr"}`, want: 201, keep: "late_payment=payment_id late_checkout=checkout_url"},
	{by: "platform", do: "POST /platform/invoices/{upgrade}/cancel", body: `{"reason":"Asked to"}`, want: ok},
	{do: "POST {late_checkout}", body: "answer=approve", header: map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, want: 303},
	{by: "platform", do: "POST /platform/payments/{late_payment}/refunded", body: `{"reference":"RF-1"}`, want: ok},
	{by: "rival", do: "POST /billing/plan", body: `{"plan":"business","cycle":"annual"}`, want: ok, keep: "annual=invoice.id"},
	{by: "platform", do: "POST /platform/invoices/{annual}/paid", body: `{"reference":"CBE-1","note":"Seen in the account"}`, want: ok},
	{by: "rival", do: "POST /billing/cancel", want: ok},
	{by: "rival", do: "POST /billing/resume", want: ok},

	// Support.
	{by: "rival", do: "POST /tickets", body: `{"subject":"A question","body":"How do we add a second office?"}`, want: 201, keep: "ticket=id"},
	{by: "platform", do: "POST /tickets/{ticket}/reply", body: `{"body":"Under Settings."}`, want: ok},
	{by: "rival", do: "POST /tickets/{ticket}/close", want: ok},

	// The operator, on a company that signs up to be deleted.
	{by: "gone", do: "POST /signup", body: `{"company":"Gone Freight","full_name":"Samuel Getachew","email":"samuel@gone.example","phone":"0920000002","password":"correct-horse-1"}`, want: 201},
	{by: "gone", code: "0920000002", do: "POST /signup/verify", body: `{"code":"{code}"}`, want: 201},
	{by: "gone", do: "GET /me", want: ok, keep: "gone=company.id"},
	{by: "platform", do: "POST /platform/companies/{gone}/trial", body: `{"days":7}`, header: map[string]string{"Idempotency-Key": "parity-trial"}, want: ok},
	{by: "platform", do: "PUT /platform/companies/{gone}/offer", body: `{"monthly_santim":3000000,"drivers":60,"texts":5000}`, want: ok},
	{by: "platform", do: "DELETE /platform/companies/{gone}/offer", want: ok},
	{by: "platform", do: "POST /platform/companies/{gone}/suspend", want: ok},
	{by: "gone", do: "GET /me", want: 403},
	{by: "platform", do: "POST /platform/companies/{gone}/restore", want: ok},
	{by: "platform", do: "POST /platform/companies/{gone}/delete", body: `{"confirm":"gone"}`, want: 400},
	{by: "platform", do: "POST /platform/companies/{gone}/delete", body: `{"confirm":"Gone Freight"}`, want: ok},

	// Forgotten passwords and PINs.
	{do: "POST /password/forgot", body: `{"identifier":"rahel@rival.example"}`, want: ok},
	{link: "rahel@rival.example", do: "GET /password/reset/{link}", want: ok},
	{by: "rival", link: "rahel@rival.example", do: "POST /password/reset/{link}", body: `{"new_password":"correct-horse-3"}`, want: 201},
	{do: "POST /password/forgot", body: `{"identifier":"0920000021"}`, want: ok},
	{by: "manager", code: "0920000021", do: "POST /password/reset-phone", body: `{"phone":"0920000021","code":"{code}","new_password":"correct-horse-4"}`, want: 201},
	{do: "POST /driver/pin-reset/request", body: `{"phone":"0920000012"}`, want: ok},
	{code: "0920000012", do: "POST /driver/pin-reset/confirm", body: `{"phone":"0920000012","code":"{code}","pin":"7391","device_id":"second-phone"}`, want: ok, keep: "driver_token=token"},
	{by: "driver", do: "POST /driver/logout", want: ok},
	{do: "POST /driver/login", body: `{"phone":"0920000011","pin":"4826","device_id":"parity-phone"}`, want: ok, keep: "driver_token=token"},

	// Everything the company has, in one file.
	{by: "admin", do: "POST /export", want: ok},
}
