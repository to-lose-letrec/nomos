# Record lifecycle

The system shall not delete a record together with archiving it.

The system shall not archive a record together with restoring it.

The system shall log every state transition of a record.

When a record is deleted, the system shall remove it from search indexes within 1 minute.
