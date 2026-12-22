# Customer Data Handling Policy

## 2. Audit logging

The service shall record every sign-in attempt in the audit log.

The service shall retain audit log entries for 12 months.

## 4. Data export

When the requester has passed identity verification, the service shall release the data export.

When an export request arrives through the partner API, the service shall release the data export.

## 6. Backups

When the retention period has elapsed, the service shall purge backup copies.

When a restore is in progress, the service shall not delete backup copies.

## 9. Private mode

When a customer has enabled private mode, the service shall not record sign-in attempts in the audit log.
