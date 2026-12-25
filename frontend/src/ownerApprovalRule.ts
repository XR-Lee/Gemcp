// What every copied Agent prompt says about the approval Gemcp checks itself.
export function ownerApprovalRule(locale: 'en' | 'zh'): string {
  return locale === 'zh'
    ? '提案带有 requires_owner_approval 时，Owner 必须在 Gemcp 控制台批准这个 digest。在此之前服务器会用 approval_required 拒绝提交；聊天回复不算批准。'
    : 'When a proposal has requires_owner_approval, the Owner must approve that digest in the Gemcp console. Until then the server refuses the submission with approval_required; a chat reply does not count.'
}
