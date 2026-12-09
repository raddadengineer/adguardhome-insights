import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@solidjs/testing-library';
import { HashRouter, Route } from '@solidjs/router';
import { copy, copyInDom } from 'panel/__tests__/helpers/copy';

vi.mock('panel/common/intl', async () =>
    (await import('panel/__tests__/helpers/copy')).createIntlMock(),
);

const apiMocks = vi.hoisted(() => ({
    getVersionJson: vi.fn(),
    beginUpdate: vi.fn(),
    getStatusUrl: vi.fn(() => '/control/status'),
    setProtection: vi.fn(),
    clientsStatus: vi.fn(),
    getProfile: vi.fn(),
    updateProfile: vi.fn(),
}));

const toastMocks = vi.hoisted(() => ({
    addErrorToast: vi.fn(),
    addSuccessToast: vi.fn(),
    addNoticeToast: vi.fn(),
}));

vi.mock('panel/api/generated', () => apiMocks);
vi.mock('panel/stores/toasts', () => toastMocks);
vi.mock('panel/stores/encryption', () => ({
    encryptionState: { enabled: false, valid_cert: false, not_after: '' },
    getTlsStatus: vi.fn(),
}));

import {
    dashboardState,
    getVersion,
    getUpdate,
    openUpdatesModal,
    closeUpdatesModal,
} from 'panel/stores/dashboard';
import { Banners } from 'panel/common/ui/Banners';

const renderWithRouter = () =>
    render(() => (
        <HashRouter>
            <Route path="/" component={() => <Banners />} />
        </HashRouter>
    ));

describe('Dual AdGuard Home & Insights updates', () => {
    beforeEach(() => {
        vi.clearAllMocks();
        window.location.hash = '';
        closeUpdatesModal();
        apiMocks.beginUpdate.mockResolvedValue(undefined);
    });

    it('stores dual update info and triggers targeted insights / upstream updates', async () => {
        apiMocks.getVersionJson.mockResolvedValue({
            disabled: false,
            new_version: 'v1.0.1+insights.0.5.0.abc1234',
            announcement_url: 'https://github.com/raddadengineer/adguardhome-insights/releases/tag/v0.5.0',
            can_autoupdate: true,
            insights_update: {
                current_upstream_version: 'v1.0.0',
                current_insights_version: 'v0.4.0',
                latest_upstream_version: 'v1.0.1',
                upstream_announcement_url: 'https://github.com/AdguardTeam/AdGuardHome/releases/tag/v1.0.1',
                upstream_update_available: true,
                latest_insights_version: 'v0.5.0',
                latest_insights_upstream_version: 'v1.0.1',
                latest_insights_full_version: 'v1.0.1+insights.0.5.0.abc1234',
                insights_announcement_url: 'https://github.com/raddadengineer/adguardhome-insights/releases/tag/v0.5.0',
                insights_update_available: true,
                insights_includes_latest_upstream: true,
                can_autoupdate_insights: true,
                can_autoupdate_upstream: true,
                reapply_command: 'sudo adguardhome-insights update',
            },
        });

        await getVersion(true);

        expect(dashboardState.isUpdateAvailable).toBe(true);
        expect(dashboardState.insightsUpdate?.latest_insights_version).toBe('v0.5.0');
        expect(toastMocks.addSuccessToast).toHaveBeenCalledWith(copy('updates_checked'));

        renderWithRouter();

        expect(screen.getByTestId('banner-update-insights')).toBeInTheDocument();
        expect(
            screen.getByText(
                copyInDom('obs_update_banner_both', {
                    upstream: 'v1.0.1',
                    insights: 'v0.5.0',
                }),
            ),
        ).toBeInTheDocument();

        fireEvent.click(screen.getByRole('button', { name: copyInDom('obs_update_details_btn') }));
        await waitFor(() => {
            expect(screen.getByTestId('updates-dialog')).toBeInTheDocument();
        });
        expect(
            screen.getByRole('button', { name: copyInDom('obs_update_action_both') }),
        ).toBeInTheDocument();

        fireEvent.click(
            screen.getByRole('button', { name: copyInDom('obs_update_action_both') }),
        );
        expect(apiMocks.beginUpdate).toHaveBeenCalledWith({ target: 'insights' });
    });

    it('offers upstream stock update + re-apply notice when upstream is ahead of Insights', async () => {
        apiMocks.getVersionJson.mockResolvedValue({
            disabled: false,
            new_version: 'v1.0.2',
            announcement_url: 'https://github.com/AdguardTeam/AdGuardHome/releases/tag/v1.0.2',
            can_autoupdate: true,
            insights_update: {
                current_upstream_version: 'v1.0.0',
                current_insights_version: 'v0.4.0',
                latest_upstream_version: 'v1.0.2',
                upstream_announcement_url: 'https://github.com/AdguardTeam/AdGuardHome/releases/tag/v1.0.2',
                upstream_update_available: true,
                latest_insights_version: 'v0.4.0',
                latest_insights_upstream_version: 'v1.0.0',
                insights_update_available: false,
                insights_includes_latest_upstream: false,
                can_autoupdate_insights: false,
                can_autoupdate_upstream: true,
                reapply_command: 'sudo adguardhome-insights update',
            },
        });

        await getVersion(true);
        renderWithRouter();

        expect(screen.getByTestId('banner-update-upstream-ahead')).toBeInTheDocument();

        openUpdatesModal();
        await waitFor(() => {
            expect(screen.getByTestId('updates-dialog')).toBeInTheDocument();
        });
        expect(
            screen.getByText(
                copyInDom('obs_update_reapply_note', { version: 'v1.0.2' }),
            ),
        ).toBeInTheDocument();

        await getUpdate('upstream');
        expect(apiMocks.beginUpdate).toHaveBeenCalledWith({ target: 'upstream' });
    });
});
