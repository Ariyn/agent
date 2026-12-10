# Tool search

## 요약

- 도구가 많으면 `defer_loading: true`로 일부 정의를 지연 로딩할 수 있다. `namespace`는 기능이 가까운 도구를 묶는 데 쓰인다.
- 호스팅 방식은 요청에 선언한 후보 중 필요한 도구를 API가 찾아 로딩한다. 클라이언트 방식은 모델의 `tool_search_call`을 애플리케이션이 받아 검색하고 같은 `call_id`를 가진 `tool_search_output`으로 정의를 반환한다.
- 모델과 API 설정이 기능을 지원하는지 확인해야 한다. 검색 결과도 하네스의 세션별 노출 권한을 따라야 한다.

## 자체 하네스에서 확인할 점

도구가 늘어나면 등록 목록, 세션에서 허용된 도구, 이번 응답에 로딩된 도구를 식별할 수 있게 한다. 즉시 노출과 지연 로딩을 비교할 때 입력 토큰, 검색 추가 왕복, 정확한 도구 선택률을 기록한다.

[원문 · Tool search](https://developers.openai.com/api/docs/guides/tools-tool-search)
