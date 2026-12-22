import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import ActionBar from './ActionBar';

function renderPriceReview(priceTargetField?: 'regular_price' | 'sale_price') {
  return render(
    <ActionBar
      state="review"
      entity="price"
      productBound
      busy={null}
      disabled={false}
      priceTargetField={priceTargetField}
      onApprove={() => {}}
      onReject={() => {}}
      onCancel={() => {}}
    />,
  );
}

describe('ActionBar price review', () => {
  it.each([
    ['regular_price', 'Approval will update the regular price on this product'],
    ['sale_price', 'Approval will update the sale price on this product'],
    [undefined, 'Approval will update the regular price on this product'],
  ] as const)('names the price that approval changes for %s', (field, copy) => {
    renderPriceReview(field);

    expect(screen.getByText(copy)).toBeInTheDocument();
  });
});
