#![no_std]
//! Pay-as-you-go balance for eSIM Pay. A user prepays a token deposit per plan, the operator
//! charges reported usage at the price the user signed, and on close the operator gets what was
//! charged and the user gets the rest.
use soroban_sdk::{
    Address, BytesN, Env, contract, contracterror, contractevent, contractimpl, contracttype,
    token::TokenClient,
};

#[contracterror]
#[derive(Copy, Clone, Debug, Eq, PartialEq, PartialOrd, Ord)]
#[repr(u32)]
pub enum Error {
    PlanExists = 1,
    InvalidDeposit = 2,
    InvalidPrice = 3,
    InvalidExpiry = 4,
    PlanNotFound = 5,
    PlanClosed = 6,
    StaleReport = 7,
    InvalidAmount = 8,
    AbovePrice = 9,
    ExceedsDeposit = 10,
    PlanExpired = 11,
    NotExpired = 12,
    NotAllowed = 13,
    Overflow = 14,
}

#[contracttype]
#[derive(Clone, Debug, Eq, PartialEq)]
pub struct Plan {
    pub user: Address,
    pub deposit: i128,
    pub charged: i128,
    pub price_per_mb: i128,
    /// Report ids start at 1; 0 means no report yet.
    pub last_report_id: u64,
    pub expires_at: u64,
    pub closed: bool,
}

#[contracttype]
enum DataKey {
    Operator,
    Token,
    Plan(BytesN<32>),
}

#[contractevent]
pub struct Opened {
    #[topic]
    pub plan_id: BytesN<32>,
    pub user: Address,
    pub deposit: i128,
    pub price_per_mb: i128,
    pub expires_at: u64,
}

#[contractevent]
pub struct Charged {
    #[topic]
    pub plan_id: BytesN<32>,
    pub report_id: u64,
    pub mb: u64,
    pub amount: i128,
    pub charged: i128,
}

#[contractevent]
pub struct Closed {
    #[topic]
    pub plan_id: BytesN<32>,
    pub to_operator: i128,
    pub to_user: i128,
}

// A ledger closes about every 5 s. A plan entry is kept for its remaining lifetime plus 30 days
// (518_400 ledgers) so the user can still close after expiry, capped at the network's max TTL.
// An entry that outlives its TTL is archived, not deleted, and can be restored with its funds.
const SECS_PER_LEDGER: u64 = 5;
const MARGIN_LEDGERS: u64 = 518_400;

#[contract]
pub struct Balance;

#[contractimpl]
impl Balance {
    pub fn __constructor(env: Env, operator: Address, token: Address) {
        env.storage().instance().set(&DataKey::Operator, &operator);
        env.storage().instance().set(&DataKey::Token, &token);
    }

    pub fn version(_env: Env) -> u32 {
        1
    }

    pub fn open(
        env: Env,
        user: Address,
        plan_id: BytesN<32>,
        deposit: i128,
        price_per_mb: i128,
        expires_at: u64,
    ) -> Result<(), Error> {
        user.require_auth();
        let key = DataKey::Plan(plan_id.clone());
        if env.storage().persistent().has(&key) {
            return Err(Error::PlanExists);
        }
        if deposit <= 0 {
            return Err(Error::InvalidDeposit);
        }
        if price_per_mb <= 0 {
            return Err(Error::InvalidPrice);
        }
        if expires_at <= env.ledger().timestamp() {
            return Err(Error::InvalidExpiry);
        }
        token(&env).transfer(&user, &env.current_contract_address(), &deposit);
        let plan = Plan {
            user: user.clone(),
            deposit,
            charged: 0,
            price_per_mb,
            last_report_id: 0,
            expires_at,
            closed: false,
        };
        save(&env, &key, &plan);
        Opened {
            plan_id,
            user,
            deposit,
            price_per_mb,
            expires_at,
        }
        .publish(&env);
        Ok(())
    }

    pub fn charge(
        env: Env,
        plan_id: BytesN<32>,
        report_id: u64,
        mb: u64,
        amount: i128,
    ) -> Result<(), Error> {
        operator(&env).require_auth();
        let key = DataKey::Plan(plan_id.clone());
        let mut plan = load(&env, &key)?;
        if plan.closed {
            return Err(Error::PlanClosed);
        }
        if env.ledger().timestamp() >= plan.expires_at {
            return Err(Error::PlanExpired);
        }
        if report_id <= plan.last_report_id {
            return Err(Error::StaleReport);
        }
        if amount <= 0 {
            return Err(Error::InvalidAmount);
        }
        let max = i128::from(mb)
            .checked_mul(plan.price_per_mb)
            .ok_or(Error::Overflow)?;
        if amount > max {
            return Err(Error::AbovePrice);
        }
        let charged = plan.charged.checked_add(amount).ok_or(Error::Overflow)?;
        if charged > plan.deposit {
            return Err(Error::ExceedsDeposit);
        }
        plan.charged = charged;
        plan.last_report_id = report_id;
        save(&env, &key, &plan);
        Charged {
            plan_id,
            report_id,
            mb,
            amount,
            charged,
        }
        .publish(&env);
        Ok(())
    }

    pub fn close(env: Env, plan_id: BytesN<32>, caller: Address) -> Result<(), Error> {
        caller.require_auth();
        let key = DataKey::Plan(plan_id.clone());
        let mut plan = load(&env, &key)?;
        if plan.closed {
            return Err(Error::PlanClosed);
        }
        let operator = operator(&env);
        if caller != operator {
            if caller != plan.user {
                return Err(Error::NotAllowed);
            }
            if env.ledger().timestamp() < plan.expires_at {
                return Err(Error::NotExpired);
            }
        }
        let refund = plan
            .deposit
            .checked_sub(plan.charged)
            .ok_or(Error::Overflow)?;
        plan.closed = true;
        save(&env, &key, &plan);
        let token = token(&env);
        let this = env.current_contract_address();
        if plan.charged > 0 {
            token.transfer(&this, &operator, &plan.charged);
        }
        if refund > 0 {
            token.transfer(&this, &plan.user, &refund);
        }
        Closed {
            plan_id,
            to_operator: plan.charged,
            to_user: refund,
        }
        .publish(&env);
        Ok(())
    }

    pub fn plan(env: Env, plan_id: BytesN<32>) -> Result<Plan, Error> {
        load(&env, &DataKey::Plan(plan_id))
    }
}

fn operator(env: &Env) -> Address {
    env.storage().instance().get(&DataKey::Operator).unwrap()
}

fn token(env: &Env) -> TokenClient<'_> {
    let id: Address = env.storage().instance().get(&DataKey::Token).unwrap();
    TokenClient::new(env, &id)
}

fn load(env: &Env, key: &DataKey) -> Result<Plan, Error> {
    env.storage()
        .persistent()
        .get(key)
        .ok_or(Error::PlanNotFound)
}

fn save(env: &Env, key: &DataKey, plan: &Plan) {
    let ledgers = plan.expires_at.saturating_sub(env.ledger().timestamp()) / SECS_PER_LEDGER;
    let ttl = u32::try_from(ledgers.saturating_add(MARGIN_LEDGERS))
        .unwrap_or(u32::MAX)
        .min(env.storage().max_ttl());
    env.storage().persistent().set(key, plan);
    env.storage().persistent().extend_ttl(key, ttl, ttl);
    env.storage().instance().extend_ttl(ttl, ttl);
}

#[cfg(test)]
mod test;
