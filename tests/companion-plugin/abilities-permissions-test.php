<?php

require_once __DIR__ . '/bootstrap.php';
require_once WOOAGENT_TEST_ROOT . '/companion-plugin/includes/abilities-products.php';
require_once WOOAGENT_TEST_ROOT . '/companion-plugin/includes/abilities-orders.php';
require_once WOOAGENT_TEST_ROOT . '/companion-plugin/includes/abilities-customers.php';

/** What WooCommerce hands back for a negative ID: an empty product that save() would create. */
final class WooAgent_Test_Blank_Product {
	public static $saves = 0;

	public function __call( $name, $args ) {
		if ( 'save' === $name ) {
			self::$saves++;
		}
		if ( 'is_type' === $name ) {
			return false;
		}
		return '_ids' === substr( $name, -4 ) ? array() : null;
	}
}

function wc_get_product( $id ) {
	return $id < 0 ? new WooAgent_Test_Blank_Product() : false;
}

wooagent_companion_register_product_abilities();
wooagent_companion_register_order_abilities();
wooagent_companion_register_customer_abilities();

wooagent_test_run(
	'registers the complete ability surface with closed input schemas',
	static function (): void {
		$expected = array(
			'wooagent-products/list',
			'wooagent-products/get',
			'wooagent-products/list-categories',
			'wooagent-products/update',
			'wooagent-products/variations-list',
			'wooagent-orders/list',
			'wooagent-orders/get',
			'wooagent-orders/add-note',
			'wooagent-customers/get',
		);
		$actual = array_keys( $GLOBALS['wooagent_test_abilities'] );
		sort( $expected );
		sort( $actual );

		wooagent_test_expect_same( $expected, $actual, 'The registered ability names changed.' );

		foreach ( $GLOBALS['wooagent_test_abilities'] as $ability ) {
			wooagent_test_expect_true( is_callable( $ability['permission_callback'] ?? null ), 'Every ability needs a callable permission callback.' );
			wooagent_test_expect_same( false, $ability['input_schema']['additionalProperties'] ?? null, 'Every input schema must reject unknown properties.' );
		}
	}
);

wooagent_test_run(
	'denies every ability without WordPress capabilities',
	static function (): void {
		$GLOBALS['wooagent_test_caps'] = array();
		foreach ( $GLOBALS['wooagent_test_abilities'] as $ability ) {
			wooagent_test_expect_false( call_user_func( $ability['permission_callback'] ), 'An ability was available without a required capability.' );
		}
	}
);

wooagent_test_run(
	'allows product reads and writes only through their existing capabilities',
	static function (): void {
		$GLOBALS['wooagent_test_caps'] = array( 'read_private_products' => true );
		wooagent_test_expect_true( wooagent_products_read_permission(), 'read_private_products must allow product reads.' );
		wooagent_test_expect_false( wooagent_products_write_permission(), 'read_private_products must not allow product writes.' );

		$GLOBALS['wooagent_test_caps'] = array( 'edit_products' => true );
		wooagent_test_expect_true( wooagent_products_read_permission(), 'edit_products must allow product reads.' );
		wooagent_test_expect_true( wooagent_products_write_permission(), 'edit_products must allow product writes.' );
	}
);

/**
 * Signs in one of the two test roles against a fake store.
 *
 * Product 10 and its variation 11 are the vendor's. Product 20 and its
 * variation 21 are someone else's private product. Variation 31 has no parent,
 * variation 32's parent is gone, 40 is a page and 999 does not exist.
 */
function wooagent_test_sign_in( string $role ): void {
	$GLOBALS['wooagent_test_posts'] = array(
		10 => array( 'type' => 'product' ),
		11 => array( 'type' => 'product_variation', 'parent' => 10 ),
		20 => array( 'type' => 'product' ),
		21 => array( 'type' => 'product_variation', 'parent' => 20 ),
		31 => array( 'type' => 'product_variation', 'parent' => 0 ),
		32 => array( 'type' => 'product_variation', 'parent' => 999 ),
		40 => array( 'type' => 'page' ),
	);

	if ( 'vendor' === $role ) {
		$GLOBALS['wooagent_test_caps']        = array(
			'edit_products'    => true,
			'edit_shop_orders' => true,
		);
		$GLOBALS['wooagent_test_object_caps'] = array(
			'edit_post' => array( 10 => true ),
			'read_post' => array( 10 => true ),
		);
		return;
	}

	$GLOBALS['wooagent_test_caps'] = array_fill_keys(
		array(
			'edit_products',
			'edit_others_products',
			'publish_products',
			'read_private_products',
			'edit_shop_orders',
			'edit_others_shop_orders',
			'read_private_shop_orders',
			'list_users',
		),
		true
	);

	$every_product                        = array_fill_keys( array( 10, 11, 20, 21, 31, 32 ), true );
	$GLOBALS['wooagent_test_object_caps'] = array(
		'edit_post' => $every_product,
		'read_post' => $every_product,
	);
}

function wooagent_test_allowed( string $ability, $input ) {
	return call_user_func( $GLOBALS['wooagent_test_abilities'][ $ability ]['permission_callback'], $input );
}

/** Each case is an ability, its input and whether the vendor is allowed. The store-wide role always is. */
function wooagent_test_expect_cases( array $cases ): void {
	foreach ( array( 'vendor', 'store-wide' ) as $role ) {
		wooagent_test_sign_in( $role );
		foreach ( $cases as list( $ability, $input, $vendor_allowed ) ) {
			wooagent_test_expect_same(
				'vendor' === $role ? $vendor_allowed : true,
				wooagent_test_allowed( $ability, $input ),
				sprintf( '%s %s gave the wrong answer for the %s role.', $ability, json_encode( $input ), $role )
			);
		}
	}
}

wooagent_test_run(
	'checks product updates against the named product',
	static function (): void {
		$update = 'wooagent-products/update';
		wooagent_test_expect_cases(
			array(
				array( $update, array( 'id' => 10 ), true ),
				array( $update, array( 'id' => 11 ), true ),
				array( $update, array( 'id' => 20 ), false ),
				array( $update, array( 'id' => '20' ), false ),
				array( $update, array( 'id' => 21 ), false ),
				array( $update, array( 'id' => 20, 'sale_price' => '5' ), false ),
				array( $update, array( 'id' => 31 ), false ),
				array( $update, array( 'id' => 32 ), false ),
				array( $update, array( 'id' => 40 ), true ),
				array( $update, array( 'id' => 999 ), true ),
			)
		);
	}
);

wooagent_test_run(
	'requires publish_products to publish a product or make it private',
	static function (): void {
		$update = 'wooagent-products/update';
		wooagent_test_expect_cases(
			array(
				array( $update, array( 'id' => 10, 'status' => 'publish' ), false ),
				array( $update, array( 'id' => 10, 'status' => 'private' ), false ),
				array( $update, array( 'id' => 10, 'status' => 'draft' ), true ),
				array( $update, array( 'id' => 10, 'status' => 'pending' ), true ),
			)
		);
	}
);

wooagent_test_run(
	'checks single product reads against the named product',
	static function (): void {
		$get        = 'wooagent-products/get';
		$variations = 'wooagent-products/variations-list';
		wooagent_test_expect_cases(
			array(
				array( $get, array( 'id' => 10 ), true ),
				array( $get, array( 'id' => 11 ), true ),
				array( $get, array( 'id' => 20 ), false ),
				array( $get, array( 'id' => 21 ), false ),
				array( $get, array( 'id' => 31 ), false ),
				array( $get, array( 'id' => 32 ), false ),
				array( $get, array( 'id' => 40 ), true ),
				array( $get, array( 'id' => 999 ), true ),
				array( $variations, array( 'product_id' => 10 ), true ),
				array( $variations, array( 'product_id' => 20 ), false ),
				array( $variations, array( 'product_id' => 20, 'id' => 10 ), false ),
				array( 'wooagent-products/list-categories', array(), true ),
			)
		);
	}
);

wooagent_test_run(
	'keeps the general product capability in front of the per-product check',
	static function (): void {
		wooagent_test_sign_in( 'vendor' );
		$GLOBALS['wooagent_test_caps'] = array();
		wooagent_test_expect_false( wooagent_test_allowed( 'wooagent-products/update', array( 'id' => 10 ) ), 'edit_post alone must not allow updates.' );
		wooagent_test_expect_false( wooagent_test_allowed( 'wooagent-products/get', array( 'id' => 10 ) ), 'read_post alone must not allow reads.' );
	}
);

wooagent_test_run(
	'resolves the product a permission check applies to',
	static function (): void {
		wooagent_test_sign_in( 'vendor' );
		wooagent_test_expect_same( 10, wooagent_product_permission_id( array( 'id' => 10 ), 'id' ), 'A product resolves to itself.' );
		wooagent_test_expect_same( 10, wooagent_product_permission_id( array( 'product_id' => 11 ), 'product_id' ), 'A variation resolves to its parent.' );
		wooagent_test_expect_same( 31, wooagent_product_permission_id( array( 'id' => 31 ), 'id' ), 'A variation with no parent resolves to itself.' );
		wooagent_test_expect_same( 32, wooagent_product_permission_id( array( 'id' => 32 ), 'id' ), 'A variation whose parent does not exist resolves to itself.' );
		foreach ( array( null, 'text', array(), array( 'id' => 0 ), array( 'id' => 40 ), array( 'id' => 999 ) ) as $input ) {
			wooagent_test_expect_same( 0, wooagent_product_permission_id( $input, 'id' ), 'No product must resolve to 0.' );
		}
	}
);

wooagent_test_run(
	'lists unpublished products only with edit_others_products',
	static function (): void {
		$list = 'wooagent-products/list';
		wooagent_test_expect_cases(
			array(
				array( $list, array(), true ),
				array( $list, array( 'status' => null ), true ),
				array( $list, array( 'status' => 'publish' ), true ),
				array( $list, array( 'status' => 'any' ), false ),
				array( $list, array( 'status' => 'draft' ), false ),
				array( $list, array( 'status' => 'pending' ), false ),
				array( $list, array( 'status' => 'private' ), false ),
				array( $list, array( 'status' => array( 'publish' ) ), false ),
			)
		);

		$GLOBALS['wooagent_test_caps'] = array( 'edit_others_products' => true );
		wooagent_test_expect_false( wooagent_test_allowed( $list, array( 'status' => 'any' ) ), 'The product read check must still apply.' );
	}
);

wooagent_test_run(
	'limits order abilities to store-wide order capabilities',
	static function (): void {
		wooagent_test_expect_cases(
			array(
				array( 'wooagent-orders/list', array(), false ),
				array( 'wooagent-orders/get', array( 'id' => 50 ), false ),
				array( 'wooagent-orders/add-note', array( 'id' => 50, 'note' => 'Note' ), false ),
			)
		);

		$GLOBALS['wooagent_test_caps'] = array( 'read_private_shop_orders' => true );
		wooagent_test_expect_true( wooagent_orders_read_permission(), 'read_private_shop_orders must allow order reads.' );
		wooagent_test_expect_false( wooagent_orders_write_permission(), 'read_private_shop_orders must not allow order notes.' );

		$GLOBALS['wooagent_test_caps'] = array( 'edit_others_shop_orders' => true );
		wooagent_test_expect_true( wooagent_orders_write_permission(), 'edit_others_shop_orders must allow order notes.' );
	}
);

wooagent_test_run(
	'checks customer reads against the named customer',
	static function (): void {
		$get = 'wooagent-customers/get';
		wooagent_test_expect_cases(
			array(
				array( $get, array( 'id' => 7 ), false ),
				array( $get, array(), false ),
			)
		);

		wooagent_test_sign_in( 'vendor' );
		$GLOBALS['wooagent_test_object_caps']['edit_user'] = array( 7 => true, 0 => true );
		wooagent_test_expect_true( wooagent_test_allowed( $get, array( 'id' => 7 ) ), 'edit_user on the customer must allow the read.' );
		wooagent_test_expect_false( wooagent_test_allowed( $get, array( 'id' => 8 ) ), 'edit_user on one customer must not allow another.' );
		wooagent_test_expect_false( wooagent_test_allowed( $get, array( 'id' => 0 ) ), 'Without an ID only list_users applies.' );
		wooagent_test_expect_false( wooagent_test_allowed( $get, array() ), 'Without an ID only list_users applies.' );
	}
);

foreach (
	array(
		'update'          => array( 'wooagent_products_update_execute', array( 'id' => 1e19, 'name' => 'Name' ) ),
		'get'             => array( 'wooagent_products_get_execute', array( 'id' => 1e19 ) ),
		'variations-list' => array( 'wooagent_products_variations_list_execute', array( 'product_id' => 1e19 ) ),
	) as $ability => list( $execute, $args )
) {
	wooagent_test_run(
		"products/{$ability} does not find an ID that is not a positive integer",
		static function () use ( $execute, $args ): void {
			WooAgent_Test_Blank_Product::$saves = 0;
			$result                             = $execute( $args );

			wooagent_test_expect_instance_of( 'WP_Error', $result, 'An error was expected.' );
			wooagent_test_expect_same( 'wooagent_product_not_found', $result->get_error_code(), 'The error code must be the not-found one.' );
			wooagent_test_expect_same( array( 'status' => 404 ), $result->get_error_data(), 'The status must be 404.' );
			wooagent_test_expect_same( 0, WooAgent_Test_Blank_Product::$saves, 'Nothing must be saved.' );
		}
	);
}

wooagent_test_finish();
