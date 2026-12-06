# Financial Infrastructure + Risk Engine

A financial correctness system built in Go and Echo v5, with PostgreSQL as the financial source of truth, Redis for ephemeral counters and queue infrastructure, and Asynq for reliable background job processing.

> **Disclaimer**: This repository demonstrates financial-ledger invariants, idempotency, concurrency control, auditability, reconciliation, and risk-workflow architecture. It is not a regulated payment processor and does not implement real payment rails, KYC/AML compliance, PCI card processing, production key management, multi-region consensus, disaster-recovery certification, or regulated accounting policy.
