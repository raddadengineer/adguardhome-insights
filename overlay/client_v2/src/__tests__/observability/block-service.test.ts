import { describe, it, expect, vi, beforeEach } from 'vitest';

const mocks = vi.hoisted(() => ({
    blockedServicesSchedule: vi.fn(),
    blockedServicesAll: vi.fn(),
    blockedServicesScheduleUpdate: vi.fn().mockResolvedValue(undefined),
    addErrorToast: vi.fn(),
    addSuccessToast: vi.fn(),
    createUndoToast: vi.fn((message: string, undoLabel: string, onUndo: () => void) => ({
        message,
        undoLabel,
        onUndo,
    })),
}));

vi.mock('panel/api/generated', () => ({
    blockedServicesSchedule: mocks.blockedServicesSchedule,
    blockedServicesAll: mocks.blockedServicesAll,
    blockedServicesScheduleUpdate: mocks.blockedServicesScheduleUpdate,
}));
vi.mock('panel/stores/toasts', () => ({
    addErrorToast: mocks.addErrorToast,
    addSuccessToast: mocks.addSuccessToast,
    createUndoToast: mocks.createUndoToast,
}));
vi.mock('panel/common/intl', async () =>
    (await import('panel/__tests__/helpers/copy')).createIntlMock(),
);

import {
    allowBlockedService,
    blockService,
    getBlockedServices,
    servicesState,
} from 'panel/stores/services';
import { resetStore } from 'panel/__tests__/helpers/resetStore';

describe('blockService and allowBlockedService', () => {
    beforeEach(() => {
        vi.clearAllMocks();
        mocks.blockedServicesScheduleUpdate.mockResolvedValue(undefined);
        resetStore(servicesState, {
            initialized: true,
            list: { ids: [] },
            allServices: [
                {
                    id: 'tiktok',
                    name: 'TikTok',
                    icon_svg: '',
                    rules: [],
                    group_id: 'social_network',
                },
            ],
        });
    });

    it('blocks and allows a service and emits undo toasts', async () => {
        mocks.blockedServicesSchedule
            .mockResolvedValueOnce({ ids: [] })
            .mockResolvedValueOnce({ ids: ['tiktok'] });
        await getBlockedServices();
        const blocked = await blockService('tiktok');
        expect(blocked).toBe(true);
        expect(mocks.addSuccessToast).toHaveBeenCalledTimes(1);

        mocks.blockedServicesSchedule.mockResolvedValueOnce({ ids: [] });
        const allowed = await allowBlockedService('tiktok');
        expect(allowed).toBe(true);
        expect(mocks.addSuccessToast).toHaveBeenCalledTimes(2);
    });
});
