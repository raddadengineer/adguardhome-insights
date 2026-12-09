/**
 * Combined upstream AdGuard Home and Insights release status.
 */
export interface InsightsUpdateInfo {
    current_upstream_version: string;
    current_insights_version?: string;
    latest_upstream_version?: string;
    upstream_announcement_url?: string;
    upstream_update_available: boolean;
    latest_insights_version?: string;
    latest_insights_upstream_version?: string;
    latest_insights_full_version?: string;
    insights_announcement_url?: string;
    insights_update_available: boolean;
    insights_includes_latest_upstream: boolean;
    can_autoupdate_insights: boolean;
    can_autoupdate_upstream: boolean;
    reapply_command?: string;
    upstream_error?: string;
    insights_error?: string;
}
