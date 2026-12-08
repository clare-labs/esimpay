extern crate std;

use super::*;
use soroban_sdk::{
    Event, IntoVal, InvokeError, Symbol,
    testutils::{
        Address as _, AuthorizedFunction, AuthorizedInvocation, Events as _, Ledger as _, MockAuth,
        MockAuthInvoke,
    },
    token::StellarAssetClient,
};

const DEPOSIT: i128 = 100_0000000; // 100 USDC, 7 decimals
const PRICE: i128 = 100_000; // 0.01 USDC per MB
const NOW: u64 = 1_000_000;
const EXPIRES: u64 = NOW + 30 * 24 * 3600;

struct Setup<'a> {
    env: &'a Env,
    client: BalanceClient<'a>,
    token: TokenClient<'a>,
    contract: Address,
    operator: Address,
    user: Address,
}

impl<'a> Setup<'a> {
    fn new(env: &'a Env) -> Self {
        env.mock_all_auths();
        env.ledger().set_timestamp(NOW);
        let operator = Address::generate(env);
        let user = Address::generate(env);
        let sac = env.register_stellar_asset_contract_v2(Address::generate(env));
        let contract = env.register(Balance, (&operator, &sac.address()));
        let s = Setup {
            env,
            client: BalanceClient::new(env, &contract),
            token: TokenClient::new(env, &sac.address()),
            contract,
            operator,
            user: user.clone(),
        };
        s.mint(&user, DEPOSIT);
        s
    }

    fn mint(&self, to: &Address, amount: i128) {
        StellarAssetClient::new(self.env, &self.token.address).mint(to, &amount);
    }

    fn open(&self, n: u8) -> BytesN<32> {
        let id = plan_id(self.env, n);
        self.client
            .open(&self.user, &id, &DEPOSIT, &PRICE, &EXPIRES);
        id
    }

    fn balance(&self, a: &Address) -> i128 {
        self.token.balance(a)
    }
}

fn plan_id(env: &Env, n: u8) -> BytesN<32> {
    BytesN::from_array(env, &[n; 32])
}

#[test]
fn version_is_1() {
    let env = Env::default();
    assert_eq!(Setup::new(&env).client.version(), 1);
}

#[test]
fn happy_path_operator_close() {
    let env = Env::default();
    let s = Setup::new(&env);
    let id = s.open(1);
    assert_eq!(s.balance(&s.user), 0);
    assert_eq!(s.balance(&s.contract), DEPOSIT);

    s.client.charge(&id, &1, &100, &(100 * PRICE));
    s.client.charge(&id, &2, &50, &(50 * PRICE));
    s.client.charge(&id, &7, &10, &(10 * PRICE - 1));
    let total = 160 * PRICE - 1;
    assert_eq!(s.balance(&s.contract), DEPOSIT, "charge moves no tokens");

    s.client.close(&id, &s.operator);
    assert_eq!(s.balance(&s.operator), total);
    assert_eq!(s.balance(&s.user), DEPOSIT - total);
    assert_eq!(s.balance(&s.contract), 0);
    let plan = s.client.plan(&id);
    assert_eq!(
        plan,
        Plan {
            user: s.user.clone(),
            deposit: DEPOSIT,
            charged: total,
            price_per_mb: PRICE,
            last_report_id: 7,
            expires_at: EXPIRES,
            closed: true,
        }
    );
}

#[test]
fn user_close_after_expiry() {
    let env = Env::default();
    let s = Setup::new(&env);
    let id = s.open(1);
    s.client.charge(&id, &1, &300, &(300 * PRICE));

    env.ledger().set_timestamp(EXPIRES);
    s.client.close(&id, &s.user);
    assert_eq!(s.balance(&s.operator), 300 * PRICE);
    assert_eq!(s.balance(&s.user), DEPOSIT - 300 * PRICE);
    assert_eq!(s.balance(&s.contract), 0);
}

#[test]
fn zero_charge_full_refund() {
    let env = Env::default();
    let s = Setup::new(&env);
    let id = s.open(1);
    s.client.close(&id, &s.operator);
    assert_eq!(s.balance(&s.user), DEPOSIT);
    assert_eq!(s.balance(&s.operator), 0);
    assert_eq!(s.balance(&s.contract), 0);
}

#[test]
fn two_concurrent_plans_isolated() {
    let env = Env::default();
    let s = Setup::new(&env);
    let other = Address::generate(&env);
    let other_deposit = 40_0000000;
    s.mint(&other, other_deposit);

    let a = s.open(1);
    let b = plan_id(&env, 2);
    s.client
        .open(&other, &b, &other_deposit, &(2 * PRICE), &(EXPIRES + 1));
    s.client.charge(&a, &1, &100, &(100 * PRICE));
    s.client.charge(&b, &1, &10, &(20 * PRICE));
    assert_eq!(s.balance(&s.contract), DEPOSIT + other_deposit);

    // Plan a cannot spend plan b's money even though the contract holds it.
    assert_eq!(
        s.client.try_charge(&a, &2, &u64::MAX, &DEPOSIT),
        Err(Ok(Error::ExceedsDeposit))
    );

    let b_before = s.client.plan(&b);
    s.client.close(&a, &s.operator);
    assert_eq!(s.balance(&s.operator), 100 * PRICE);
    assert_eq!(s.balance(&s.user), DEPOSIT - 100 * PRICE);
    assert_eq!(s.balance(&other), 0);
    assert_eq!(s.balance(&s.contract), other_deposit);
    assert_eq!(s.client.plan(&b), b_before);

    env.ledger().set_timestamp(EXPIRES + 1);
    s.client.close(&b, &other);
    assert_eq!(s.balance(&other), other_deposit - 20 * PRICE);
    assert_eq!(s.balance(&s.operator), 120 * PRICE);
    assert_eq!(s.balance(&s.contract), 0);
}

#[test]
fn events_published() {
    let env = Env::default();
    let s = Setup::new(&env);
    let id = s.open(1);
    assert_eq!(
        env.events().all().filter_by_contract(&s.contract),
        [Opened {
            plan_id: id.clone(),
            user: s.user.clone(),
            deposit: DEPOSIT,
            price_per_mb: PRICE,
            expires_at: EXPIRES,
        }
        .to_xdr(&env, &s.contract)]
    );
    s.client.charge(&id, &1, &10, &(10 * PRICE));
    assert_eq!(
        env.events().all().filter_by_contract(&s.contract),
        [Charged {
            plan_id: id.clone(),
            report_id: 1,
            mb: 10,
            amount: 10 * PRICE,
            charged: 10 * PRICE,
        }
        .to_xdr(&env, &s.contract)]
    );
    s.client.close(&id, &s.operator);
    assert_eq!(
        env.events().all().filter_by_contract(&s.contract),
        [Closed {
            plan_id: id,
            to_operator: 10 * PRICE,
            to_user: DEPOSIT - 10 * PRICE,
        }
        .to_xdr(&env, &s.contract)]
    );
}

// --- open rejections ---

#[test]
fn open_rejects_duplicate_plan_id() {
    let env = Env::default();
    let s = Setup::new(&env);
    let id = s.open(1);
    let other = Address::generate(&env);
    s.mint(&other, DEPOSIT);
    assert_eq!(
        s.client.try_open(&other, &id, &DEPOSIT, &PRICE, &EXPIRES),
        Err(Ok(Error::PlanExists))
    );
    assert_eq!(s.client.plan(&id).user, s.user);
    assert_eq!(s.balance(&other), DEPOSIT);
}

#[test]
fn open_rejects_non_positive_deposit() {
    let env = Env::default();
    let s = Setup::new(&env);
    let id = plan_id(&env, 1);
    for d in [0, -1] {
        assert_eq!(
            s.client.try_open(&s.user, &id, &d, &PRICE, &EXPIRES),
            Err(Ok(Error::InvalidDeposit))
        );
    }
}

#[test]
fn open_rejects_non_positive_price() {
    let env = Env::default();
    let s = Setup::new(&env);
    let id = plan_id(&env, 1);
    for p in [0, -1] {
        assert_eq!(
            s.client.try_open(&s.user, &id, &DEPOSIT, &p, &EXPIRES),
            Err(Ok(Error::InvalidPrice))
        );
    }
}

#[test]
fn open_rejects_expiry_not_in_future() {
    let env = Env::default();
    let s = Setup::new(&env);
    let id = plan_id(&env, 1);
    for e in [NOW, NOW - 1] {
        assert_eq!(
            s.client.try_open(&s.user, &id, &DEPOSIT, &PRICE, &e),
            Err(Ok(Error::InvalidExpiry))
        );
    }
}

// --- charge rejections ---

#[test]
fn charge_unknown_plan() {
    let env = Env::default();
    let s = Setup::new(&env);
    assert_eq!(
        s.client.try_charge(&plan_id(&env, 9), &1, &1, &PRICE),
        Err(Ok(Error::PlanNotFound))
    );
}

#[test]
fn charge_above_agreed_price() {
    let env = Env::default();
    let s = Setup::new(&env);
    let id = s.open(1);
    assert_eq!(
        s.client.try_charge(&id, &1, &10, &(10 * PRICE + 1)),
        Err(Ok(Error::AbovePrice))
    );
    assert_eq!(
        s.client.try_charge(&id, &1, &0, &1),
        Err(Ok(Error::AbovePrice))
    );
    s.client.charge(&id, &1, &10, &(10 * PRICE));
    assert_eq!(s.client.plan(&id).charged, 10 * PRICE);
}

#[test]
fn charge_rejects_non_positive_amount() {
    let env = Env::default();
    let s = Setup::new(&env);
    let id = s.open(1);
    for a in [0, -1] {
        assert_eq!(
            s.client.try_charge(&id, &1, &10, &a),
            Err(Ok(Error::InvalidAmount))
        );
    }
}

#[test]
fn charge_exceeding_deposit() {
    let env = Env::default();
    let s = Setup::new(&env);
    let id = s.open(1);
    assert_eq!(
        s.client.try_charge(&id, &1, &u64::MAX, &(DEPOSIT + 1)),
        Err(Ok(Error::ExceedsDeposit))
    );
}

#[test]
fn charge_exceeding_deposit_cumulatively() {
    let env = Env::default();
    let s = Setup::new(&env);
    let id = s.open(1);
    s.client.charge(&id, &1, &u64::MAX, &(DEPOSIT - 10));
    assert_eq!(
        s.client.try_charge(&id, &2, &u64::MAX, &11),
        Err(Ok(Error::ExceedsDeposit))
    );
    // Exactly the deposit is allowed.
    s.client.charge(&id, &2, &u64::MAX, &10);
    assert_eq!(s.client.plan(&id).charged, DEPOSIT);
    assert_eq!(
        s.client.try_charge(&id, &3, &u64::MAX, &1),
        Err(Ok(Error::ExceedsDeposit))
    );
    s.client.close(&id, &s.operator);
    assert_eq!(s.balance(&s.operator), DEPOSIT);
    assert_eq!(s.balance(&s.user), 0);
    assert_eq!(s.balance(&s.contract), 0);
}

#[test]
fn charge_replayed_report_id() {
    let env = Env::default();
    let s = Setup::new(&env);
    let id = s.open(1);
    s.client.charge(&id, &5, &10, &(10 * PRICE));
    for r in [5, 4, 0] {
        assert_eq!(
            s.client.try_charge(&id, &r, &10, &(10 * PRICE)),
            Err(Ok(Error::StaleReport))
        );
    }
    assert_eq!(s.client.plan(&id).charged, 10 * PRICE);
    assert_eq!(s.client.plan(&id).last_report_id, 5);
}

#[test]
fn charge_after_expiry() {
    let env = Env::default();
    let s = Setup::new(&env);
    let id = s.open(1);
    env.ledger().set_timestamp(EXPIRES);
    assert_eq!(
        s.client.try_charge(&id, &1, &10, &(10 * PRICE)),
        Err(Ok(Error::PlanExpired))
    );
}

#[test]
fn charge_after_close() {
    let env = Env::default();
    let s = Setup::new(&env);
    let id = s.open(1);
    s.client.close(&id, &s.operator);
    assert_eq!(
        s.client.try_charge(&id, &1, &10, &(10 * PRICE)),
        Err(Ok(Error::PlanClosed))
    );
}

#[test]
fn charge_multiplication_overflow() {
    let env = Env::default();
    let s = Setup::new(&env);
    let id = plan_id(&env, 1);
    s.client.open(&s.user, &id, &DEPOSIT, &i128::MAX, &EXPIRES);
    assert_eq!(
        s.client.try_charge(&id, &1, &2, &1),
        Err(Ok(Error::Overflow))
    );
}

// --- close rejections ---

#[test]
fn user_close_before_expiry() {
    let env = Env::default();
    let s = Setup::new(&env);
    let id = s.open(1);
    env.ledger().set_timestamp(EXPIRES - 1);
    assert_eq!(s.client.try_close(&id, &s.user), Err(Ok(Error::NotExpired)));
    assert_eq!(s.balance(&s.contract), DEPOSIT);
}

#[test]
fn stranger_close() {
    let env = Env::default();
    let s = Setup::new(&env);
    let id = s.open(1);
    let stranger = Address::generate(&env);
    for t in [NOW, EXPIRES] {
        env.ledger().set_timestamp(t);
        assert_eq!(
            s.client.try_close(&id, &stranger),
            Err(Ok(Error::NotAllowed))
        );
    }
    assert_eq!(s.balance(&s.contract), DEPOSIT);
}

#[test]
fn double_close() {
    let env = Env::default();
    let s = Setup::new(&env);
    let id = s.open(1);
    s.client.charge(&id, &1, &10, &(10 * PRICE));
    s.client.close(&id, &s.operator);
    env.ledger().set_timestamp(EXPIRES);
    for who in [&s.operator, &s.user] {
        assert_eq!(s.client.try_close(&id, who), Err(Ok(Error::PlanClosed)));
    }
    assert_eq!(s.balance(&s.operator), 10 * PRICE);
    assert_eq!(s.balance(&s.user), DEPOSIT - 10 * PRICE);
}

#[test]
fn close_and_plan_unknown() {
    let env = Env::default();
    let s = Setup::new(&env);
    let id = plan_id(&env, 9);
    assert_eq!(
        s.client.try_close(&id, &s.operator),
        Err(Ok(Error::PlanNotFound))
    );
    assert_eq!(s.client.try_plan(&id), Err(Ok(Error::PlanNotFound)));
}

// --- auth ---

fn call<'a>(
    contract: &'a Address,
    f: &'a str,
    args: soroban_sdk::Vec<soroban_sdk::Val>,
) -> MockAuthInvoke<'a> {
    MockAuthInvoke {
        contract,
        fn_name: f,
        args,
        sub_invokes: &[],
    }
}

#[test]
fn auth_recorded_for_each_call() {
    let env = Env::default();
    let s = Setup::new(&env);
    let id = plan_id(&env, 1);
    s.client.open(&s.user, &id, &DEPOSIT, &PRICE, &EXPIRES);
    assert_eq!(
        env.auths(),
        [(
            s.user.clone(),
            AuthorizedInvocation {
                function: AuthorizedFunction::Contract((
                    s.contract.clone(),
                    Symbol::new(&env, "open"),
                    (&s.user, &id, DEPOSIT, PRICE, EXPIRES).into_val(&env),
                )),
                sub_invocations: std::vec![AuthorizedInvocation {
                    function: AuthorizedFunction::Contract((
                        s.token.address.clone(),
                        Symbol::new(&env, "transfer"),
                        (&s.user, &s.contract, DEPOSIT).into_val(&env),
                    )),
                    sub_invocations: std::vec![],
                }],
            }
        )]
    );

    s.client.charge(&id, &1, &10, &(10 * PRICE));
    assert_eq!(
        env.auths(),
        [(
            s.operator.clone(),
            AuthorizedInvocation {
                function: AuthorizedFunction::Contract((
                    s.contract.clone(),
                    Symbol::new(&env, "charge"),
                    (&id, 1u64, 10u64, 10 * PRICE).into_val(&env),
                )),
                sub_invocations: std::vec![],
            }
        )]
    );

    env.ledger().set_timestamp(EXPIRES);
    s.client.close(&id, &s.user);
    assert_eq!(
        env.auths(),
        [(
            s.user.clone(),
            AuthorizedInvocation {
                function: AuthorizedFunction::Contract((
                    s.contract.clone(),
                    Symbol::new(&env, "close"),
                    (&id, &s.user).into_val(&env),
                )),
                sub_invocations: std::vec![],
            }
        )]
    );
}

#[test]
fn auth_open_binds_signed_price() {
    let env = Env::default();
    let s = Setup::new(&env);
    let id = plan_id(&env, 1);
    let signed = MockAuth {
        address: &s.user,
        invoke: &MockAuthInvoke {
            contract: &s.contract,
            fn_name: "open",
            args: (&s.user, &id, DEPOSIT, PRICE, EXPIRES).into_val(&env),
            sub_invokes: &[call(
                &s.token.address,
                "transfer",
                (&s.user, &s.contract, DEPOSIT).into_val(&env),
            )],
        },
    };
    // The user signed PRICE; the same signature cannot open at a higher price.
    let r = s.client.mock_auths(&[signed.clone()]).try_open(
        &s.user,
        &id,
        &DEPOSIT,
        &(2 * PRICE),
        &EXPIRES,
    );
    assert_eq!(r, Err(Err(InvokeError::Abort)));
    assert_eq!(s.client.try_plan(&id), Err(Ok(Error::PlanNotFound)));

    s.client
        .mock_auths(&[signed])
        .open(&s.user, &id, &DEPOSIT, &PRICE, &EXPIRES);
    assert_eq!(s.client.plan(&id).price_per_mb, PRICE);
}

#[test]
fn auth_charge_requires_operator() {
    let env = Env::default();
    let s = Setup::new(&env);
    let id = s.open(1);
    let args = (&id, 1u64, 10u64, 10 * PRICE).into_val(&env);
    let invoke = call(&s.contract, "charge", args);
    let r = s
        .client
        .mock_auths(&[MockAuth {
            address: &s.user,
            invoke: &invoke,
        }])
        .try_charge(&id, &1, &10, &(10 * PRICE));
    assert_eq!(r, Err(Err(InvokeError::Abort)));
    assert_eq!(s.client.plan(&id).charged, 0);

    s.client
        .mock_auths(&[MockAuth {
            address: &s.operator,
            invoke: &invoke,
        }])
        .charge(&id, &1, &10, &(10 * PRICE));
    assert_eq!(s.client.plan(&id).charged, 10 * PRICE);
}

#[test]
fn auth_close_requires_caller() {
    let env = Env::default();
    let s = Setup::new(&env);
    let id = s.open(1);
    // The user cannot close early by naming the operator as caller.
    let invoke = call(&s.contract, "close", (&id, &s.operator).into_val(&env));
    let r = s
        .client
        .mock_auths(&[MockAuth {
            address: &s.user,
            invoke: &invoke,
        }])
        .try_close(&id, &s.operator);
    assert_eq!(r, Err(Err(InvokeError::Abort)));
    assert_eq!(s.balance(&s.contract), DEPOSIT);

    s.client
        .mock_auths(&[MockAuth {
            address: &s.operator,
            invoke: &invoke,
        }])
        .close(&id, &s.operator);
    assert_eq!(s.balance(&s.user), DEPOSIT);
}
