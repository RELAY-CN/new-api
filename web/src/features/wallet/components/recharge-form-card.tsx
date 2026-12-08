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
import { Gift, Loader2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { TitledCard } from '@/components/ui/titled-card'

interface RechargeFormCardProps {
  redemptionCode: string
  onRedemptionCodeChange: (code: string) => void
  onRedeem: () => void
  redeeming: boolean
}

export function RechargeFormCard({
  redemptionCode,
  onRedemptionCodeChange,
  onRedeem,
  redeeming,
}: RechargeFormCardProps) {
  const { t } = useTranslation()
  return (
    <TitledCard title={t('Have a Code?')} icon={<Gift className='size-4' />}>
      <form
        className='space-y-3'
        onSubmit={(event) => {
          event.preventDefault()
          onRedeem()
        }}
      >
        <Label htmlFor='redemption-code'>{t('Redemption Code')}</Label>
        <div className='grid grid-cols-[minmax(0,1fr)_auto] gap-2'>
          <Input
            id='redemption-code'
            value={redemptionCode}
            onChange={(event) => onRedemptionCodeChange(event.target.value)}
            placeholder={t('Enter your redemption code')}
            disabled={redeeming}
          />
          <Button
            type='submit'
            disabled={redeeming || !redemptionCode.trim()}
            variant='outline'
          >
            {redeeming && <Loader2 className='size-4 animate-spin' />}
            {t('Redeem')}
          </Button>
        </div>
      </form>
    </TitledCard>
  )
}
