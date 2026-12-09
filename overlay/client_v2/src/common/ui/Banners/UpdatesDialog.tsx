import { Show } from 'solid-js';
import cn from 'clsx';

import { Dialog } from 'panel/common/ui/Dialog';
import { Button } from 'panel/common/ui/Button';
import intl from 'panel/common/intl';
import theme from 'panel/lib/theme';
import { MANUAL_UPDATE_LINK } from 'panel/helpers/constants';
import {
    dashboardState,
    closeUpdatesModal,
    getVersion,
    getUpdate,
} from 'panel/stores/dashboard';

import s from './UpdatesDialog.module.pcss';

export const UpdatesDialog = () => {
    const info = () => dashboardState.insightsUpdate;
    const isOpen = () => Boolean(dashboardState.updatesModalOpen);

    return (
        <Show when={isOpen() && info()}>
            {(getInfo) => {
                const data = getInfo();
                const canApplyInsights = () =>
                    data.insights_update_available && data.can_autoupdate_insights;
                const canApplyStockUpstream = () =>
                    data.upstream_update_available &&
                    !data.insights_includes_latest_upstream &&
                    data.can_autoupdate_upstream;

                return (
                    <Dialog
                        visible
                        onClose={closeUpdatesModal}
                        title={intl.getMessage('obs_update_dialog_title')}
                        class={s.dialog}
                    >
                        <div class={s.content} data-testid="updates-dialog">
                            <div class={s.cards}>
                                <div class={s.card}>
                                    <div class={s.cardHeader}>
                                        <span class={s.cardTitle}>
                                            {intl.getMessage('obs_update_upstream_heading')}
                                        </span>
                                        <span
                                            class={cn(s.badge, {
                                                [s.badgeUpdate]: data.upstream_update_available,
                                                [s.badgeOk]: !data.upstream_update_available,
                                            })}
                                        >
                                            {data.upstream_update_available
                                                ? intl.getMessage('obs_update_status_available')
                                                : intl.getMessage('obs_update_status_up_to_date')}
                                        </span>
                                    </div>
                                    <div class={s.row}>
                                        <span class={s.label}>
                                            {intl.getMessage('obs_update_current_label')}
                                        </span>
                                        <code class={s.mono}>{data.current_upstream_version}</code>
                                    </div>
                                    <Show when={data.latest_upstream_version}>
                                        <div class={s.row}>
                                            <span class={s.label}>
                                                {intl.getMessage('obs_update_latest_label')}
                                            </span>
                                            <code class={s.mono}>{data.latest_upstream_version}</code>
                                        </div>
                                    </Show>
                                    <Show when={data.upstream_announcement_url}>
                                        <a
                                            href={data.upstream_announcement_url}
                                            class={cn(theme.link.link, s.relLink)}
                                            target="_blank"
                                            rel="noopener noreferrer"
                                        >
                                            {intl.getMessage('release_notes')}
                                        </a>
                                    </Show>
                                    <Show when={data.upstream_error}>
                                        <div class={s.err}>{data.upstream_error}</div>
                                    </Show>
                                </div>

                                <div class={s.card}>
                                    <div class={s.cardHeader}>
                                        <span class={s.cardTitle}>
                                            {intl.getMessage('obs_update_insights_heading')}
                                        </span>
                                        <span
                                            class={cn(s.badge, {
                                                [s.badgeUpdate]: data.insights_update_available,
                                                [s.badgeOk]: !data.insights_update_available,
                                            })}
                                        >
                                            {data.insights_update_available
                                                ? intl.getMessage('obs_update_status_available')
                                                : intl.getMessage('obs_update_status_up_to_date')}
                                        </span>
                                    </div>
                                    <div class={s.row}>
                                        <span class={s.label}>
                                            {intl.getMessage('obs_update_current_label')}
                                        </span>
                                        <code class={s.mono}>
                                            {data.current_insights_version ||
                                                dashboardState.dnsVersion}
                                        </code>
                                    </div>
                                    <Show when={data.latest_insights_version}>
                                        <div class={s.row}>
                                            <span class={s.label}>
                                                {intl.getMessage('obs_update_latest_label')}
                                            </span>
                                            <code class={s.mono}>{data.latest_insights_version}</code>
                                        </div>
                                    </Show>
                                    <Show when={data.latest_insights_upstream_version}>
                                        <div class={s.metaNote}>
                                            {intl.getMessage('obs_update_built_on', {
                                                version: data.latest_insights_upstream_version,
                                            })}
                                        </div>
                                    </Show>
                                    <Show when={data.insights_announcement_url}>
                                        <a
                                            href={data.insights_announcement_url}
                                            class={cn(theme.link.link, s.relLink)}
                                            target="_blank"
                                            rel="noopener noreferrer"
                                        >
                                            {intl.getMessage('release_notes')}
                                        </a>
                                    </Show>
                                    <Show when={data.insights_error}>
                                        <div class={s.err}>{data.insights_error}</div>
                                    </Show>
                                </div>
                            </div>

                            <Show
                                when={
                                    data.upstream_update_available &&
                                    !data.insights_includes_latest_upstream &&
                                    data.latest_upstream_version
                                }
                            >
                                <div class={s.notice}>
                                    {intl.getMessage('obs_update_reapply_note', {
                                        version: data.latest_upstream_version ?? '',
                                    })}
                                </div>
                            </Show>

                            <Show when={data.reapply_command}>
                                <div class={s.cliBox}>
                                    <div class={s.cliHint}>
                                        {intl.getMessage('obs_update_cli_hint')}
                                    </div>
                                    <pre class={s.cliCode}>
                                        <code>{data.reapply_command}</code>
                                    </pre>
                                </div>
                            </Show>

                            <div class={s.actions}>
                                <Button
                                    variant="secondary"
                                    size="small"
                                    disabled={dashboardState.processingVersion || dashboardState.processingUpdate}
                                    onClick={() => getVersion(true)}
                                    data-testid="updates-dialog-recheck"
                                >
                                    {intl.getMessage('obs_update_check_again')}
                                </Button>

                                <Show when={canApplyStockUpstream()}>
                                    <Button
                                        variant="secondary"
                                        size="small"
                                        disabled={dashboardState.processingUpdate}
                                        onClick={() => getUpdate('upstream')}
                                        data-testid="updates-dialog-update-upstream"
                                    >
                                        {intl.getMessage('obs_update_action_upstream_stock')}
                                    </Button>
                                </Show>

                                <Show when={canApplyInsights()}>
                                    <Button
                                        variant="primary"
                                        size="small"
                                        disabled={dashboardState.processingUpdate}
                                        onClick={() => getUpdate('insights')}
                                        data-testid="updates-dialog-update-insights"
                                    >
                                        {data.upstream_update_available &&
                                        data.insights_includes_latest_upstream
                                            ? intl.getMessage('obs_update_action_both')
                                            : intl.getMessage('obs_update_action_insights')}
                                    </Button>
                                </Show>

                                <Show
                                    when={
                                        (data.insights_update_available ||
                                            data.upstream_update_available) &&
                                        !canApplyInsights() &&
                                        !canApplyStockUpstream()
                                    }
                                >
                                    <a
                                        href={MANUAL_UPDATE_LINK}
                                        target="_blank"
                                        rel="noopener noreferrer"
                                    >
                                        <Button variant="primary" size="small">
                                            {intl.getMessage('update_how_to')}
                                        </Button>
                                    </a>
                                </Show>
                            </div>
                        </div>
                    </Dialog>
                );
            }}
        </Show>
    );
};
