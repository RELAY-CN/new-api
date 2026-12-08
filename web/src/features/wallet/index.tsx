/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { useMutation, useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { Button } from '@/components/ui/button'
import { getSelf } from '@/lib/api'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'

import { transferAffiliateQuota } from './api'
import { TransferDialog } from './components/dialogs/transfer-dialog'
import { RechargeFormCard } from './components/recharge-form-card'
import { SubscriptionPlansCard } from './components/subscription-plans-card'
import { WalletStatsCard } from './components/wallet-stats-card'
import { useRedemption } from './hooks/use-redemption'

export function Wallet() {
  const { t } = useTranslation()
  const [redemptionCode, setRedemptionCode] = useState('')
  const [transferDialogOpen, setTransferDialogOpen] = useState(false)
  const { redeeming, redeemCode } = useRedemption()
  const userQuery = useQuery({
    queryKey: ['wallet', 'user'],
    queryFn: async () => requireServerSuccess(await getSelf()).data,
  })
  const user = userQuery.data ?? null

  const transfer = useMutation({
    mutationFn: async (quota: number) =>
      requireServerSuccess(await transferAffiliateQuota({ quota })),
    onSuccess: () => {
      toast.success(t('Transfer successful'))
    },
    onError: (error) => handleServerError(error, t('Transfer failed')),
  })

  const handleRedeem = async () => {
    if (await redeemCode(redemptionCode)) {
      setRedemptionCode('')
      await userQuery.refetch()
    }
  }

  const handleTransfer = async (quota: number) => {
    try {
      await transfer.mutateAsync(quota)
    } catch {
      // 错误已由 mutation 提示，保留对话框供用户重试。
      return false
    }
    await userQuery.refetch()
    return true
  }

  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>{t('Wallet')}</SectionPageLayout.Title>
      <SectionPageLayout.Content>
        <div className='mx-auto flex w-full max-w-7xl flex-col gap-4 sm:gap-5'>
          {userQuery.isError ? (
            <ErrorState onRetry={() => void userQuery.refetch()} />
          ) : (
            <WalletStatsCard user={user} loading={userQuery.isPending} />
          )}
          <RechargeFormCard
            redemptionCode={redemptionCode}
            onRedemptionCodeChange={setRedemptionCode}
            onRedeem={handleRedeem}
            redeeming={redeeming}
          />
          <SubscriptionPlansCard />
          {(user?.aff_quota ?? 0) > 0 && (
            <Button
              variant='outline'
              className='self-start'
              onClick={() => setTransferDialogOpen(true)}
            >
              {t('Transfer to Balance')}
            </Button>
          )}
        </div>
        <TransferDialog
          open={transferDialogOpen}
          onOpenChange={setTransferDialogOpen}
          onConfirm={handleTransfer}
          availableQuota={user?.aff_quota ?? 0}
          transferring={transfer.isPending}
        />
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}
