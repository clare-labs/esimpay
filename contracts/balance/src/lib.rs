#![no_std]
use soroban_sdk::{Env, contract, contractimpl};

#[contract]
pub struct Balance;

#[contractimpl]
impl Balance {
    pub fn version(_env: Env) -> u32 {
        1
    }
}

#[cfg(test)]
mod test {
    use super::*;

    #[test]
    fn version_is_1() {
        let env = Env::default();
        let client = BalanceClient::new(&env, &env.register(Balance, ()));
        assert_eq!(client.version(), 1);
    }
}
