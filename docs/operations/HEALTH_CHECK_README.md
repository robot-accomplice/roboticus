# Health Check System

## Overview
I've created a comprehensive health check system that runs hourly and stores results in a structured format.

## Components

### 1. Main Health Monitor (`hourly_health_monitor.py`)
- Comprehensive system health checks including:
  - Disk space usage monitoring
  - Memory usage checks
  - File system operations verification
  - System information collection
- Stores results in JSON format
- Tracks response times and error conditions

### 2. Data Storage
- `hourly_health_results.json` - Historical health check data (keeps 7 days)
- `latest_health_summary.json` - Current status summary
- Each record includes:
  - Unique ID and timestamp
  - Overall system status (healthy/degraded/unhealthy/error)
  - Individual check results
  - Response time in milliseconds
  - Error messages if any

## Usage

### Manual Execution
```bash
python3 hourly_health_monitor.py
```

### View Latest Results
```bash
cat latest_health_summary.json
```

### View Historical Data
```bash
cat hourly_health_results.json
```

## Health Check Details

The system performs these checks:

1. **Disk Space Check**
   - Monitors disk usage percentage
   - Status: pass (<90%), warn (≥90%), fail (error)

2. **Memory Usage Check**
   - Platform-specific memory monitoring
   - Status: pass (available), fail (error), info (not available)

3. **File System Check**
   - Tests basic read/write operations
   - Status: pass (working), fail (error)

## Status Definitions

- **healthy**: All checks passed, system operating normally
- **degraded**: Some warnings but no critical failures
- **unhealthy**: One or more critical checks failed
- **error**: Health check execution failed

## Data Retention

- Hourly results: 7 days (168 entries)
- Summary data: Always current

## Integration Notes

Due to current database constraints, the cron scheduling functionality is not available. The health check can be run manually or integrated with external scheduling systems.

## Example Output

```json
{
  "id": "20260412_193343",
  "timestamp": "2026-04-12T19:33:43.304868",
  "status": "healthy",
  "component": "system_health",
  "response_time_ms": 7,
  "checks": [
    {
      "name": "disk_space",
      "status": "pass",
      "usage_percent": 42,
      "details": "Disk usage: 42% of 1.8Ti"
    }
  ]
}
```